#!/bin/bash

set -euo pipefail

CA_DIR=/etc/assisted-service
CA_KEY="${CA_DIR}/agent-service-ca.key"
CA_CRT="${CA_DIR}/service-ca-cert.crt"
SERVER_KEY="${CA_DIR}/agent-service-server.key"
SERVER_CRT="${CA_DIR}/agent-service-server.crt"

if [ -f "${SERVER_CRT}" ] && [ -f "${SERVER_KEY}" ]; then
    echo "Server TLS certificate already exists, skipping generation"
    exit 0
fi

if [ ! -f "${CA_KEY}" ] || [ ! -f "${CA_CRT}" ]; then
    echo "CA certificate not found at ${CA_DIR}" >&2
    exit 1
fi

# shellcheck disable=SC1091
source /etc/assisted/rendezvous-host.env

echo "Generating TLS server certificate for assisted-service"

# RHCOS does not ship openssl, so run it from the baremetal-installer
# release image instead, which does.
# shellcheck disable=SC1091
source /usr/local/bin/release-image.sh
OPENSSL_IMAGE=$(image_for baremetal-installer)

PKI_CONFIG=/opt/agent/pki-config.json
algorithm=$(jq -r '.algorithm' "${PKI_CONFIG}")

tmpdir=$(mktemp -d)
trap 'podman image rm -f "${OPENSSL_IMAGE}" >/dev/null 2>&1 || true; rm -rf "${tmpdir}"' EXIT

openssl() {
    podman run -u=root --rm \
        -v "${tmpdir}:${tmpdir}:rw,z" \
        -v "${CA_DIR}:${CA_DIR}:rw,z" \
        --entrypoint=/usr/bin/openssl \
        "${OPENSSL_IMAGE}" \
        "$@"
}

case "${algorithm}" in
    RSA)
        key_size=$(jq -r '.rsa.keySize' "${PKI_CONFIG}")
        echo "Generating RSA-${key_size} server key"
        openssl genrsa -out "${tmpdir}/server.key" "${key_size}" 2>/dev/null
        ;;
    ECDSA)
        curve=$(jq -r '.ecdsa.curve' "${PKI_CONFIG}")
        case "${curve}" in
            P256) openssl_curve=prime256v1 ;;
            P384) openssl_curve=secp384r1 ;;
            P521) openssl_curve=secp521r1 ;;
            *)    echo "Unknown ECDSA curve: ${curve}" >&2; exit 1 ;;
        esac
        echo "Generating ECDSA ${curve} server key"
        openssl ecparam -genkey -name "${openssl_curve}" -noout -out "${tmpdir}/server.key" 2>/dev/null
        ;;
    *)
        echo "Unknown key algorithm: ${algorithm}" >&2
        exit 1
        ;;
esac

# Create a SAN configuration for the server certificate
cat > "${tmpdir}/san.cnf" <<EOF
[req]
distinguished_name = req_dn
req_extensions = v3_req
prompt = no

[req_dn]
CN = assisted-service

[v3_req]
subjectAltName = @alt_names

[alt_names]
DNS.1 = localhost
IP.1 = 127.0.0.1
IP.2 = ${NODE_ZERO_IP}
EOF

# Generate the CSR
openssl req -new -key "${tmpdir}/server.key" -out "${tmpdir}/server.csr" -config "${tmpdir}/san.cnf"

# Sign the server certificate with the CA (valid for 1 day)
openssl x509 -req -in "${tmpdir}/server.csr" \
    -CA "${CA_CRT}" -CAkey "${CA_KEY}" -CAcreateserial \
    -out "${tmpdir}/server.crt" \
    -days 1 \
    -extensions v3_req -extfile "${tmpdir}/san.cnf" 2>/dev/null

cp "${tmpdir}/server.key" "${SERVER_KEY}"
cp "${tmpdir}/server.crt" "${SERVER_CRT}"
chmod 0600 "${SERVER_KEY}" "${SERVER_CRT}"

# Create a combined CA bundle (system trust + service CA) for client
# containers to mount as their system trust store.
cat /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem "${CA_CRT}" \
    > "${CA_DIR}/tls-ca-bundle.pem"

echo "Server TLS certificate generated successfully"
