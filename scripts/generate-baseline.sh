#!/usr/bin/env bash
# Run from the checkout root with PostgreSQL 15 server and client tools on PATH.
set -euo pipefail

for tool in initdb pg_ctl pg_dump; do
    version="$("$tool" --version)"
    if [[ "$version" != *"(PostgreSQL) 15."* ]]; then
        echo "Expected PostgreSQL 15 tools, found $version" >&2
        exit 1
    fi
done

# Only our private socket. Neither a default cluster nor TCP is reachable.
scratch="$(mktemp -d /tmp/scanorama-baseline.XXXXXXXX)"
cleanup() {
    if [[ -f "$scratch/data/postmaster.pid" ]]; then
        pg_ctl -D "$scratch/data" -m fast -w stop || return 1
    fi
    rm -rf -- "$scratch"
}
trap cleanup EXIT
export TEST_DB_HOST="$scratch" TEST_DB_USER=baseline TEST_DB_NAME=postgres TEST_DB_PORT=5432
initdb -D "$scratch/data" -U "$TEST_DB_USER" --no-locale -E UTF8 -A trust
pg_ctl -D "$scratch/data" -l "$scratch/server.log" -o "-h '' -k $scratch -p $TEST_DB_PORT" -w start
go test -tags=integration -count=1 -run '^TestBaselineFromHistory$' ./internal/db -args -write-baseline
