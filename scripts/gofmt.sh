#!/bin/bash

# gofmt of the Go toolchain go.mod pins, the one CI runs. The gofmt on PATH can
# be another release that formats differently: the toolchain line only switches
# the go command. go downloads the pinned toolchain if it is not installed.
# This overrides any GOTOOLCHAIN the caller has set, "local" included, to match
# CI: offline without that release, the script fails.
# Without a toolchain line (go mod tidy drops one that equals the go line), the
# version on the go line is the pin.
# Usage: scripts/gofmt.sh [GOFMT ARGUMENT...]

set -euo pipefail

root=$(dirname "$0")/..
toolchain=$(sed -n 's/^toolchain //p' "$root/go.mod" || true)
if [[ -z $toolchain ]]; then
    version=$(sed -n 's/^go \([0-9][^ ]*\).*/\1/p' "$root/go.mod" || true)
    if [[ -z $version ]]; then
        echo "no toolchain or go line read from go.mod: cannot tell which gofmt to run" >&2
        exit 1
    fi
    # Toolchain names have a patch number: "go 1.27" means go1.27.0.
    [[ $version == *.*.* || $version == *rc* ]] || version=$version.0
    toolchain=go$version
fi
goroot=$(GOTOOLCHAIN=$toolchain go env GOROOT)
exec "$goroot/bin/gofmt" "$@"
