#!/bin/bash

# Print the HTTP headers for assisted-service requests. These are passed to
# curl on stdin (-H @-) so that the auth token never appears in a command line
# (and hence never in xtrace output, process listings or the journal).
assisted_headers() {
    local method=${1:-GET}
    cat <<EOH
Authorization: ${USER_AUTH_TOKEN}
Accept: application/json
EOH
    if [[ "$method" == "POST" || "$method" == "PATCH" ]]; then
        echo "Content-Type: application/json"
    fi
}

curl_assisted_service() {
    local endpoint=$1
    local method=${2:-GET}
    local additional_options=("${@:3}")  # Capture all arguments starting from the third one
    local baseURL="${SERVICE_BASE_URL}api/assisted-install/v2"

    assisted_headers "${method}" | curl -s -S \
        --cacert /etc/assisted-service/service-ca-cert.crt \
        -H @- -X "${method}" "${additional_options[@]}" "${baseURL}${endpoint}"
}
