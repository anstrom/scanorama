#!/bin/bash

# Fails when a job in main.yml asks for a token permission that release.yml does
# not grant. release.yml calls main.yml, and GitHub then refuses to start the
# release ("startup_failure"), which no pull request run would show.
#
# Usage: check-release-permissions.sh [called-workflow] [calling-workflow]

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
called=${1:-.github/workflows/main.yml}
caller=${2:-.github/workflows/release.yml}

needed=$(yq -r '[.permissions, .jobs[].permissions] | .[] | select(. != null)
    | to_entries | .[] | select(.value != "none") | .key + " " + .value' "$called" | sort -u)
if [ -z "$needed" ]; then
    echo "::error::No permissions found in $called"
    exit 1
fi

missing=0
while read -r scope level; do
    # Permissions on the calling job would replace the workflow's.
    granted=$(scope=$scope yq -r '(.jobs.ci.permissions // .permissions)[strenv(scope)] // "none"' "$caller")
    if [ "$granted" != write ] && [ "$granted" != "$level" ]; then
        echo "::error::$called needs '$scope: $level' but $caller grants '$scope: $granted'"
        missing=1
    fi
done <<<"$needed"

[ "$missing" -eq 0 ] && echo "$caller grants every permission $called asks for"
exit "$missing"
