#!/bin/bash

# Fails when a test log shows that a test left its scratch database behind.
# Usage: check-scratch-cleanup.sh LOG
#
# The warnings come from test/helpers/scratch.go, test/integration_test.go and
# internal/db/migration_test.go. A failed cleanup does not fail its test,
# so the log is the only place it shows.

set -euo pipefail

log=${1:?usage: check-scratch-cleanup.sh LOG}

# A warning starts its line, after the "file.go:12: " of t.Logf if a test
# logged it. Anywhere else it is a test quoting the text.
pattern='^( +[^ ]+\.go:[0-9]+: )?(cannot drop scratch database|Warning: (could not drop scratch database|Could not (clean up|connect to drop) test database)) '

status=0
found=$(grep -E "$pattern" "$log") || status=$?
case $status in
0)
    echo "::error::Tests left scratch databases behind. Look for a connection, query or server that a test does not close."
    echo "$found"
    exit 1
    ;;
1) echo "No scratch database was left behind." ;;
*) exit "$status" ;;
esac
