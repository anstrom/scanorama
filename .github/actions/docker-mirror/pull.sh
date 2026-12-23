#!/bin/bash

# Runs an image pull with a time limit and retries it. The Docker daemon falls
# back to Docker Hub when the mirror answers with an error, but not when it
# stalls, so the last attempt goes without the mirror. A retry keeps the layers
# already pulled.
#
# Usage: pull.sh COMMAND...    e.g. pull.sh docker pull --quiet alpine

set -euo pipefail

attempts=3
limit=${PULL_TIMEOUT:-120}

for ((attempt = 1; attempt <= attempts; attempt++)); do
    if ((attempt == attempts)); then
        # An empty list: a reload ignores a removed key and keeps the mirror.
        config=$(jq '."registry-mirrors" = []' /etc/docker/daemon.json)
        sudo tee /etc/docker/daemon.json <<<"$config" >/dev/null
        sudo systemctl reload docker
        sleep 2
    fi
    if timeout "$limit" "$@"; then
        exit 0
    fi
    echo "::warning::Image pull attempt $attempt of $attempts failed or timed out"
done
exit 1
