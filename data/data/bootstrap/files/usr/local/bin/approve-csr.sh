#!/usr/bin/env bash

# shellcheck disable=SC1091  # using path on bootstrap machine
. /usr/local/bin/bootstrap-service-record.sh

KUBECONFIG="${1}"

# Largest number of kubelet client certificates this service will hand out,
# zero meaning no limit. A CSR carries nothing that says whether the node
# asking for it belongs to the control plane, so the control plane is bounded
# by count instead: the installer passes the control plane and arbiter replica
# count on the platforms where cluster-machine-approver takes over for the
# workers, and zero on platform none, where nothing else would approve them.
MAX_NODES="${2:-0}"

# Networks the machines are placed on, passed by the installer through the
# unit. A kubelet serves on an address of the node it runs on, so a serving
# request may only name addresses out of these. An empty list leaves the
# addresses unchecked.
MACHINE_NETWORKS="${APPROVE_CSR_MACHINE_NETWORKS:-}"

# The domain the cluster answers on, passed by the installer through the unit.
# A node is never reachable under one of the names the cluster serves under
# that domain, so a serving request naming one is asking to stand in for the
# cluster. An empty domain leaves the names unchecked.
CLUSTER_DOMAIN="${APPROVE_CSR_CLUSTER_DOMAIN:-}"

# Attributes shared by every kubelet client CSR that the machine-config-operator
# bootstrapper issues on behalf of a node joining the cluster.
readonly CLIENT_SIGNER="kubernetes.io/kube-apiserver-client-kubelet"
readonly CLIENT_REQUESTER="system:serviceaccount:openshift-machine-config-operator:node-bootstrapper"
readonly CLIENT_GROUPS="system:authenticated,system:serviceaccounts,system:serviceaccounts:openshift-machine-config-operator"
readonly CLIENT_USAGES="client auth,digital signature,key encipherment"

# Attributes shared by every kubelet serving CSR, which a node requests for
# itself once it holds the client certificate issued above.
readonly SERVING_SIGNER="kubernetes.io/kubelet-serving"
readonly SERVING_GROUPS="system:authenticated,system:nodes"
readonly SERVING_USAGES="digital signature,server auth"

readonly NODE_ORG="system:nodes"

# subject_field prints the values a PEM encoded certificate request carries for
# one subject field, comma joined. Joining means a second value of the same
# field cannot hide behind the first, which matters for the organization: every
# organization becomes a group once the certificate is used.
#   1 - field name, e.g. CN or O   2 - PEM encoded certificate request
subject_field() {
    printf '%s' "${2}" |
        openssl req -noout -subject -nameopt sep_multiline,utf8 2>/dev/null |
        sed -n "s/^ *${1}=//p" |
        paste -sd, -
}

# request_sans prints the subject alternative names a PEM encoded certificate
# request carries, or nothing at all when it carries none.
#   1 - PEM encoded certificate request
request_sans() {
    printf '%s' "${1}" |
        openssl req -noout -text 2>/dev/null |
        sed -n '/X509v3 Subject Alternative Name/{n;p}'
}

# san_field prints the subject alternative names of one type carried by a PEM
# encoded certificate request, comma joined.
#   1 - SAN type as openssl prints it: DNS, "IP Address", email or URI
#   2 - PEM encoded certificate request
san_field() {
    request_sans "${2}" |
        tr ',' '\n' |
        sed -n "s/^ *${1}://p" |
        paste -sd, -
}

# ip_address_class prints the class of an address that a kubelet cannot be
# serving on, or nothing at all when the address is an ordinary unicast one.
# openssl prints IPv6 expanded, in upper case and never using the compressed
# :: form, so 2600:1f14::a3 arrives as 2600:1F14:0:0:0:0:0:A3 and ::1 arrives
# as 0:0:0:0:0:0:0:1. Each group is padded and lowered before it is examined.
#   1 - address as openssl prints it
ip_address_class() {
    local address="${1}" normalized

    case "${address}" in
        *:*) ;;
        *)
            case "${address}" in
                0.0.0.0) printf 'unspecified' ;;
                127.*) printf 'loopback' ;;
                # Every cloud serves its instance metadata here, so naming it
                # is an attempt to be trusted as the metadata service.
                169.254.169.254) printf 'metadata' ;;
                169.254.*) printf 'link-local' ;;
                22[4-9].*|23[0-9].*) printf 'multicast' ;;
                *) ;;
            esac
            return 0
            ;;
    esac

    normalized="$(printf '%s' "${address}" |
        awk -F: '{ s = ""; for (i = 1; i <= NF; i++) { s = s sprintf("%04s", tolower($i)) }
                   gsub(/ /, "0", s); print s }')"

    case "${normalized}" in
        00000000000000000000000000000000) printf 'unspecified' ;;
        00000000000000000000000000000001) printf 'loopback' ;;
        # fd00:ec2::254, the metadata service over IPv6. It is a unique local
        # address rather than a link-local one, so nothing else catches it.
        fd000ec2000000000000000000000254) printf 'metadata' ;;
        fe8*|fe9*|fea*|feb*) printf 'link-local' ;;  # fe80::/10
        ff*) printf 'multicast' ;;                   # ff00::/8
        *) ;;
    esac
}

# node_common_name validates the parts of the subject that both kinds of
# kubelet request must carry and prints the common name. It fails when the
# request does not parse, carries anything but system:nodes on its own as the
# organization, or does not name a node.
#   1 - PEM encoded certificate request
node_common_name() {
    local pem="${1}" common_name

    # A request openssl cannot parse leaves every field below empty, which
    # would otherwise read as a pass. Reject it instead.
    [ -n "$(printf '%s' "${pem}" | openssl req -noout -subject 2>/dev/null)" ] || return 1

    [ "$(subject_field O "${pem}")" = "${NODE_ORG}" ] || return 1

    common_name="$(subject_field CN "${pem}")"
    case "${common_name}" in
        "system:node:"?*) printf '%s' "${common_name}" ;;
        *) return 1 ;;
    esac
}

# ip_in_cidr reports whether an address falls inside a CIDR. Both addresses
# are turned into bit strings and compared over the length of the prefix, so a
# prefix that does not land on a nibble boundary behaves like one that does,
# and an address of one family never matches a prefix of the other. openssl
# prints IPv6 expanded while the installer writes it compressed, so the ::
# form is expanded here rather than assumed away.
#   1 - address   2 - CIDR
ip_in_cidr() {
    awk -v address="${1}" -v cidr="${2}" '
    function pad4(group) {
        while (length(group) < 4) { group = "0" group }
        return tolower(group)
    }
    function v6hex(value,   at, left, right, ln, rn, lp, rp, i, out) {
        at = index(value, "::")
        if (at > 0) {
            left = substr(value, 1, at - 1)
            right = substr(value, at + 2)
            ln = (left == "") ? 0 : split(left, lp, ":")
            rn = (right == "") ? 0 : split(right, rp, ":")
            if (ln + rn > 8) { return "" }
            out = ""
            for (i = 1; i <= ln; i++) { out = out pad4(lp[i]) }
            for (i = ln + rn; i < 8; i++) { out = out "0000" }
            for (i = 1; i <= rn; i++) { out = out pad4(rp[i]) }
            return out
        }
        if (split(value, lp, ":") != 8) { return "" }
        out = ""
        for (i = 1; i <= 8; i++) { out = out pad4(lp[i]) }
        return out
    }
    function hexbits(hex,   i, c, out) {
        out = ""
        for (i = 1; i <= length(hex); i++) {
            c = substr(hex, i, 1)
            if (!(c in bits)) { return "" }
            out = out bits[c]
        }
        return out
    }
    function v4bits(value,   parts, i, j, octet, out) {
        if (split(value, parts, ".") != 4) { return "" }
        out = ""
        for (i = 1; i <= 4; i++) {
            if (parts[i] !~ /^[0-9]+$/) { return "" }
            octet = parts[i] + 0
            if (octet > 255) { return "" }
            for (j = 7; j >= 0; j--) { out = out (int(octet / (2 ^ j)) % 2) }
        }
        return out
    }
    function tobits(value,   hex) {
        if (index(value, ":") > 0) {
            hex = v6hex(value)
            return (hex == "") ? "" : hexbits(hex)
        }
        return v4bits(value)
    }
    BEGIN {
        split("0000 0001 0010 0011 0100 0101 0110 0111 1000 1001 1010 1011 1100 1101 1110 1111", nibble, " ")
        digits = "0123456789abcdef"
        for (i = 0; i < 16; i++) { bits[substr(digits, i + 1, 1)] = nibble[i + 1] }

        if (split(cidr, parts, "/") != 2) { exit 1 }
        prefix = parts[2] + 0
        addressbits = tobits(address)
        basebits = tobits(parts[1])
        if (addressbits == "" || basebits == "") { exit 1 }
        if (length(addressbits) != length(basebits)) { exit 1 }
        if (prefix < 0 || prefix > length(addressbits)) { exit 1 }
        exit (substr(addressbits, 1, prefix) == substr(basebits, 1, prefix)) ? 0 : 1
    }'
}

# is_machine_address reports whether an address falls inside one of the
# networks the machines are placed on.
#   1 - address
is_machine_address() {
    local network
    for network in ${MACHINE_NETWORKS}; do
        if ip_in_cidr "${1}" "${network}"; then
            return 0
        fi
    done
    return 1
}

# is_cluster_name reports whether a DNS name is one the cluster answers on
# rather than the name of a node. The API is reached under api and api-int,
# and every route under apps, so nothing beneath those is ever a node.
#   1 - DNS name
is_cluster_name() {
    [ -n "${CLUSTER_DOMAIN}" ] || return 1
    case "${1}" in
        "api.${CLUSTER_DOMAIN}"|"api-int.${CLUSTER_DOMAIN}") return 0 ;;
        "apps.${CLUSTER_DOMAIN}"|*".apps.${CLUSTER_DOMAIN}") return 0 ;;
        *) return 1 ;;
    esac
}

# node_is_listed reports whether a space delimited list of node names holds
# one name. Node names are DNS names, so they never contain a space.
#   1 - space delimited list   2 - name
node_is_listed() {
    case "${1}" in
        *" ${2} "*) return 0 ;;
        *) return 1 ;;
    esac
}

# node_count prints how many names a space delimited list holds.
#   1 - space delimited list
node_count() {
    printf '%s' "${1}" | wc -w
}

# is_node_client_request reports whether a PEM encoded certificate request
# carries exactly the subject a kubelet client certificate is allowed to have.
#   1 - PEM encoded certificate request
is_node_client_request() {
    local pem="${1}" common_name

    # Declared separately: `local name=$(...)` would return the status of
    # local rather than of the command substitution.
    common_name="$(node_common_name "${pem}")" || return 1

    # A client certificate authenticates the kubelet, it never names a host,
    # so it has no use for subject alternative names of any kind.
    [ -z "$(request_sans "${pem}")" ] || return 1
}

# is_node_serving_request reports whether a PEM encoded certificate request
# carries exactly the subject a kubelet serving certificate is allowed to have,
# for the node that asked for it.
#   1 - PEM encoded certificate request   2 - requesting username
#   3 - CSR name, used only to report the address that was refused
is_node_serving_request() {
    local pem="${1}" requester="${2}" name="${3}" common_name host address class

    common_name="$(node_common_name "${pem}")" || return 1

    # A node may only ask for a serving certificate that names itself.
    [ "${common_name}" = "${requester}" ] || return 1

    # A serving certificate legitimately names hosts and addresses. The other
    # kinds of subject alternative name carry identities a kubelet never needs.
    [ -z "$(san_field email "${pem}")$(san_field URI "${pem}")" ] || return 1

    # A node is never reachable under one of the names the cluster answers on,
    # whatever the platform calls its nodes, so a request naming one is asking
    # to stand in for the cluster itself.
    for host in $(san_field DNS "${pem}" | tr ',' ' '); do
        if is_cluster_name "${host}"; then
            echo "CSR ${name} names ${host}, which the cluster answers on"
            return 1
        fi
    done

    # A kubelet serves on an address of the node it runs on, so an address no
    # node can hold whatever the install looks like names something other than
    # that node.
    for address in $(san_field 'IP Address' "${pem}" | tr ',' ' '); do
        class="$(ip_address_class "${address}")"
        if [ -n "${class}" ]; then
            echo "CSR ${name} names ${address}, which is a ${class} address"
            return 1
        fi

        # An address outside the networks the machines are placed on is only
        # reported. The networks are not cross checked against the nodes on
        # every platform, so an address outside them is not yet proof that the
        # request is wrong, and refusing it would leave a node unable to serve.
        if [ -n "${MACHINE_NETWORKS}" ] && ! is_machine_address "${address}"; then
            echo "CSR ${name} names ${address}, which is outside the machine networks"
        fi
    done
}

echo "Approving kubelet CSR requests until bootstrapping is complete..."
# Names of the requests already reported as left pending, so that each one is
# described once rather than on every pass.
logged=" "
while [ ! -f /opt/openshift/.bootkube.done ]
do
    # Approve only the kubelet client and serving requests that match every
    # expected attribute. Anything else is left pending for
    # cluster-machine-approver rather than approved here.
    csrs="$(oc --kubeconfig="$KUBECONFIG" get csr -o json 2>/dev/null)"

    # Names of the nodes already holding a client certificate. Read back from
    # the cluster rather than carried in a variable, so that the budget
    # survives the restart systemd performs when this service fails, and held
    # as names rather than as a tally, so that a node which reboots and asks
    # again does not take a second place.
    approved_nodes=" "
    while IFS= read -r approved_request
    do
        [ -n "${approved_request}" ] || continue
        approved_name="$(node_common_name \
            "$(printf '%s' "${approved_request}" | base64 --decode 2>/dev/null)")" || continue
        node_is_listed "${approved_nodes}" "${approved_name}" ||
            approved_nodes="${approved_nodes}${approved_name} "
    done <<< "$(printf '%s' "${csrs}" | jq -r --arg signer "${CLIENT_SIGNER}" '
        .items[]?
        | select(.spec.signerName == $signer)
        | select(((.status.conditions // []) | map(.type) | index("Approved")) != null)
        | .spec.request // empty')"

    while IFS=$'\t' read -r name attributes signer requester request
    do
        [ -n "${name}" ] || continue
        [ "${request}" = "<none>" ] && request=""
        pem="$(printf '%s' "${request}" | base64 --decode 2>/dev/null)"
        reason=""

        case "${attributes}" in
            client)
                client_name="$(node_common_name "${pem}")" || client_name=""
                if ! is_node_client_request "${pem}"; then
                    : # subject is unacceptable; reported below
                elif node_is_listed "${approved_nodes}" "${client_name}" ||
                    [ "${MAX_NODES}" -eq 0 ] ||
                    [ "$(node_count "${approved_nodes}")" -lt "${MAX_NODES}" ]; then
                    echo "Approving node client CSR ${name}"
                    oc --kubeconfig="$KUBECONFIG" adm certificate approve "${name}"
                    node_is_listed "${approved_nodes}" "${client_name}" ||
                        approved_nodes="${approved_nodes}${client_name} "
                    continue
                else
                    reason="client certificates already issued to ${MAX_NODES} nodes"
                fi
                ;;
            serving)
                if is_node_serving_request "${pem}" "${requester}" "${name}"; then
                    echo "Approving node serving CSR ${name}"
                    oc --kubeconfig="$KUBECONFIG" adm certificate approve "${name}"
                    continue
                fi
                ;;
            *) ;;
        esac

        case "${logged}" in
            *" ${name} "*) continue ;;
            *) logged="${logged}${name} " ;;
        esac
        echo "Leaving CSR ${name} pending: signer=${signer} requester=${requester}${reason:+ (${reason})}"
    done <<< "$(printf '%s' "${csrs}" | jq -r \
        --arg client_signer "${CLIENT_SIGNER}" \
        --arg client_requester "${CLIENT_REQUESTER}" \
        --arg client_groups "${CLIENT_GROUPS}" \
        --arg client_usages "${CLIENT_USAGES}" \
        --arg serving_signer "${SERVING_SIGNER}" \
        --arg serving_groups "${SERVING_GROUPS}" \
        --arg serving_usages "${SERVING_USAGES}" '
        # Tab is an IFS whitespace character, so an empty field would be
        # swallowed by read and shift every field after it. Never emit one.
        def or_none: if . == null or . == "" then "<none>" else . end;

        # A CSR is pending when nothing has yet added an Approved or Denied
        # condition to it.
        .items[]?
        | select(
            ((.status.conditions // []) | map(.type)) as $types
            | ($types | index("Approved")) == null and ($types | index("Denied")) == null
          )
        | [
            .metadata.name,
            (if .spec.signerName == $client_signer
                and .spec.username == $client_requester
                and (((.spec.groups // []) | sort | join(",")) == $client_groups)
                and (((.spec.usages // []) | sort | join(",")) == $client_usages)
             then "client"
             elif .spec.signerName == $serving_signer
                and ((.spec.username // "") | startswith("system:node:"))
                and (((.spec.groups // []) | sort | join(",")) == $serving_groups)
                and (((.spec.usages // []) | sort | join(",")) == $serving_usages)
             then "serving"
             else "other" end),
            (.spec.signerName | or_none),
            (.spec.username | or_none),
            (.spec.request | or_none)
          ]
        | @tsv')"

    sleep 20
done
