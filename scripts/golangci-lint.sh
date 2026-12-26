#!/bin/bash

# Runs golangci-lint from PATH or, failing that, from the Go bin directories:
# `go install` uses GOBIN, `make dev-setup` uses GOPATH/bin, and neither has to
# be on PATH.
# Usage: scripts/golangci-lint.sh [ARGUMENT...]

set -euo pipefail

if bin=$(command -v golangci-lint); then
    exec "$bin" "$@"
fi

gobin=$(go env GOBIN)
gopath=$(go env GOPATH)
gopath_bin=${gopath%%:*}/bin
for dir in "$gobin" "$gopath_bin"; do
    if [[ -n $dir && -x $dir/golangci-lint ]]; then
        exec "$dir/golangci-lint" "$@"
    fi
done

version=$(sed -n '/golangci-lint-action/,/version:/s/^ *version: *\(v[0-9.]*\).*/\1/p' \
    "$(dirname "$0")/../.github/workflows/main.yml")
searched=$gopath_bin
if [[ -n $gobin && $gobin != "$gopath_bin" ]]; then
    searched="$gobin or $gopath_bin"
fi
echo "golangci-lint not found on PATH or in $searched: run 'make dev-setup' to install $version" >&2
exit 1
