#!/bin/bash

# Tests check-scratch-cleanup.sh.

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
log=$(mktemp)
trap 'rm -f "$log"' EXIT
failures=0

expect() { # expect pass|fail LOG_LINE
    local got=pass
    printf '%s\n' "=== RUN   TestX" "$2" "--- PASS: TestX (0.01s)" >"$log"
    scripts/check-scratch-cleanup.sh "$log" >/dev/null 2>&1 || got=fail
    if [ "$got" != "$1" ]; then
        echo "FAIL expected $1: $2"
        failures=$((failures + 1))
    fi
}

drop="Warning: could not drop scratch database scanorama_test_1: pq: database is being accessed by other users"
clean="Warning: Could not clean up test database scanorama_test_1: pq: database is being accessed by other users"

scratch_connect="cannot drop scratch database scanorama_test_1: connection refused"
migration_connect="Warning: Could not connect to drop test database scanorama_test_1: dial tcp failed (cause: connection refused)"

# t.Logf, at the top level and in a subtest
expect fail "    scratch.go:30: $drop"
expect fail "        scratch.go:30: $drop"
expect fail "    migration_test.go:360: $clean"
expect fail "    migration_test.go:377: $migration_connect"
# The e2e suite writes to stderr, without a file and line.
expect fail "$drop"
expect fail "$scratch_connect"

expect pass "ok  	github.com/anstrom/scanorama/test/helpers	1.2s"
expect pass "=== RUN   TestDropScratchDatabase_LogsFailure"
# A test that quotes a warning has not failed to drop anything.
expect pass "    scratch_integration_test.go:90: [$drop]"
expect pass "    x_test.go:12: logged \"$clean\""
expect pass "        	            	\"$drop\" does not contain \"x\""
expect pass '		logf("Warning: could not drop scratch database %s: %v", name, err)'
expect pass "    x_test.go:12: [$migration_connect]"
expect pass "    x_test.go:12: logged \"$scratch_connect\""

# A log that cannot be read must not count as clean.
if scripts/check-scratch-cleanup.sh "$log.missing" >/dev/null 2>&1; then
    echo "FAIL expected a missing log to fail"
    failures=$((failures + 1))
fi

# The report names the database.
printf '%s\n' "    scratch.go:30: $drop" >"$log"
report=$(scripts/check-scratch-cleanup.sh "$log" 2>&1) || true
if [[ $report != *::error::*scanorama_test_1* ]]; then
    echo "FAIL report does not name the database: $report"
    failures=$((failures + 1))
fi

if [ "$failures" -ne 0 ]; then
    echo "$failures check-scratch-cleanup tests failed"
    exit 1
fi
echo "check-scratch-cleanup tests passed"
