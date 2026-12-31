#!/usr/bin/env bash
# From the source root matching the package, on a disposable systemd Linux machine:
#   sudo ./deploy/test-package-install.sh /absolute/path/to/package VERSION COMMIT
# Append /absolute/path/to/alpha.1-package ALPHA_COMMIT to exercise an upgrade first.
# Needs curl and jq. The script installs, reinstalls, and removes the package.
# The machine keeps the test database and config after removal.
set +x
set -euo pipefail

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[[ ( $# == 3 || $# == 5 ) && $1 == /* && -f $1 ]] ||
    fail "Usage: $0 /absolute/path/to/package VERSION COMMIT [/absolute/path/to/alpha.1-package ALPHA_COMMIT]"
if (( $# == 5 )); then
    [[ $4 == /* && -f $4 && ${4##*.} == "${1##*.}" ]] || fail "Expected a matching alpha.1 package"
fi
[[ $EUID == 0 && $(cat /proc/1/comm) == systemd ]] || fail "Run as root on a disposable systemd machine"
[[ -f internal/db/migrations/001_baseline.sql ]] || fail "Run from the matching source root"
if getent passwd scanorama >/dev/null || getent group scanorama >/dev/null ||
    [[ -e /etc/scanorama || -e /var/lib/scanorama || -e /usr/bin/scanorama ]]; then
    fail "Scanorama is already present. Use a clean machine."
fi

# Use the packaged loopback listener and prevent proxy or curl settings from
# redirecting requests. Never trace or print the API key or the generated env file.
http() {
    curl --disable --noproxy '*' --silent --show-error --max-time 5 "$@"
}

service_log() {
    journalctl --boot --unit scanorama.service --no-pager "$@"
}

report_failure() {
    local status=$?
    if (( status != 0 )); then
        service_log --output short-iso |
            sed -E 's/sk_[a-zA-Z0-9_]+/[redacted API key]/g; s/[a-fA-F0-9]{64}/[redacted hex value]/g' >&2 || true
    fi
}
trap report_failure EXIT
trap 'printf "Package check failed at line %s\n" "$LINENO" >&2' ERR

postgres_sql() {
    runuser -u postgres -- psql -XAtw -v ON_ERROR_STOP=1 -h /var/run/postgresql -d postgres -c "$1"
}

scanorama_sql() {
    runuser -u scanorama -- psql -qXAtw -v ON_ERROR_STOP=1 -h /var/run/postgresql -d scanorama -c "$1"
}

require_empty_cluster() {
    local exists
    exists=$(postgres_sql "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = 'scanorama')
                            OR EXISTS (SELECT FROM pg_database WHERE datname = 'scanorama')")
    [[ $exists == f ]] ||
        fail "The Scanorama database or role already exists"
}

assert_metadata() {
    local metadata
    metadata=$(stat -c '%U:%G %a' "$1")
    [[ $metadata == "$2" ]] || fail "Expected $2 on $1"
}

wait_for_service() {
    local deadline=$((SECONDS + 90))
    until systemctl is-active --quiet scanorama.service &&
        http --fail http://127.0.0.1:8080/api/v1/health 2>/dev/null |
            jq -e '.status == "healthy" and .checks.database == "ok"' >/dev/null; do
        (( SECONDS < deadline )) || fail "Scanorama did not become healthy within 90 seconds"
        sleep 1
    done
    systemctl is-enabled --quiet scanorama.service
}

database_identity() {
    postgres_sql "SELECT d.oid, r.oid FROM pg_database d JOIN pg_authid r ON d.datdba = r.oid
                  WHERE d.datname = 'scanorama' AND r.rolname = 'scanorama'
                    AND r.rolcanlogin AND NOT r.rolsuper AND r.rolpassword IS NULL"
}

api_key_id() {
    scanorama_sql "SELECT id FROM public.api_keys WHERE name = 'package smoke test' AND is_active"
}

check_authenticated_request() {
    # Feed the header on stdin so the credential is absent from curl's arguments.
    local status
    status=$(printf 'header = "X-API-Key: %s"\n' "$api_key" |
        http --config - --output /dev/null --write-out '%{http_code}' http://127.0.0.1:8080/api/v1/hosts)
    [[ $status == 200 ]] || fail "Authenticated request returned HTTP $status"
}

assert_version() {
    http --fail http://127.0.0.1:8080/api/v1/version |
        jq -e --arg version "$1" --arg commit "$2" '.version == $version and .commit == $commit' >/dev/null
}

service_invocation() {
    local invocation
    invocation=$(systemctl show -p InvocationID --value scanorama.service) || return
    [[ $invocation =~ ^[0-9a-f]{32}$ && $invocation != 00000000000000000000000000000000 ]] ||
        fail "Could not identify the running service invocation"
    printf '%s\n' "$invocation"
}

assert_service_removed() {
    local state
    state=$(systemctl show --all -p LoadState -p ActiveState -p UnitFileState scanorama.service)
    grep -qx 'LoadState=not-found' <<<"$state"
    grep -qx 'ActiveState=inactive' <<<"$state"
    grep -qx 'UnitFileState=' <<<"$state"
}

assert_clean_journal() {
    local messages service_errors
    journalctl --sync
    service_errors=$(service_log --priority err --output cat)
    [[ -z $service_errors ]] || fail "systemd logged a service error"
    messages=$(service_log --output cat)
    [[ -n $messages ]] || fail "No service messages found in the journal"
    if grep -Eiq '"level"[[:space:]]*:[[:space:]]*"(error|fatal|panic)"|level=(error|fatal|panic)' <<<"$messages"; then
        fail "Scanorama logged an error"
    elif [[ $? != 1 ]]; then
        fail "Could not check the Scanorama journal"
    fi
}

install_local() {
    local clusters tables
    case "$1" in
    *.deb)
        # GitHub's runner ships an initialized PostgreSQL cluster stopped.
        if command -v pg_lsclusters >/dev/null; then
            clusters=$(pg_lsclusters --no-header)
            if [[ -n $clusters ]]; then
                systemctl start postgresql
                require_empty_cluster
            fi
        fi
        apt-get install -y "$1"
        ;;
    *.rpm)
        dnf -y install "$1"
        postgresql-setup --initdb
        systemctl enable --now postgresql
        require_empty_cluster
        runuser -u postgres -- scanorama setup
        tables=$(scanorama_sql "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")
        [[ $tables == 0 ]]
        systemctl enable --now scanorama
        ;;
    *) fail "Expected a .deb or .rpm package" ;;
    esac
}

export DEBIAN_FRONTEND=noninteractive
echo "Install the package using the deployment guide"
case "$1" in
    *.deb) apt-get update -qq ;;
    *.rpm) dnf -y module enable postgresql:15 ;;
    *) fail "Expected a .deb or .rpm package" ;;
esac
if (( $# == 5 )); then
    # Supply dependencies that the released alpha.1 packages did not declare.
    case "$1" in
        *.deb) apt-get install -y libcap2-bin ;;
        *.rpm) dnf -y install postgresql-contrib ;;
    esac
fi
install_local "${4:-$1}"

echo "Check installation, peer authentication, migrations, and embedded UI"
account=$(getent passwd scanorama)
group=$(getent group scanorama)
primary_group=$(id -gn scanorama)
[[ $primary_group == scanorama && $account == *:/var/lib/scanorama:*/nologin ]]
assert_metadata /usr/bin/scanorama 'root:root 755'
assert_metadata /etc/scanorama 'root:root 755'
assert_metadata /etc/scanorama/config.yaml 'root:scanorama 640'
assert_metadata /etc/scanorama/env 'root:root 600'
assert_metadata /var/lib/scanorama 'scanorama:scanorama 755'
capabilities=$(getcap /usr/bin/nmap)
[[ $capabilities == '/usr/bin/nmap cap_net_bind_service,cap_net_admin,cap_net_raw=eip' ]]

wait_for_service
assert_metadata /run/scanorama 'scanorama:scanorama 755'
server_version=$(postgres_sql 'SHOW server_version_num')
[[ $server_version =~ ^[0-9]+$ && $server_version -ge 150000 ]]
db_identity=$(database_identity)
[[ -n $db_identity ]]
peer_connection=$(scanorama_sql "SELECT current_user = 'scanorama' AND inet_client_addr() IS NULL")
[[ $peer_connection == t ]]
if peer_error=$(runuser -u postgres -- psql -XAtw -h /var/run/postgresql -U scanorama -d scanorama -c 'SELECT 1' 2>&1); then
    fail "Another OS user could connect as scanorama"
fi
[[ $peer_error == *'Peer authentication failed for user "scanorama"'* ]]

expected_migrations=$(sha256sum internal/db/migrations/*.sql |
    awk '{sub(/^.*\//, "", $2); sub(/\.sql$/, "", $2); print $2 "|" $1}')
fresh_counts=$(scanorama_sql 'SELECT (SELECT count(*) FROM public.hosts), (SELECT count(*) FROM public.networks),
                                    (SELECT count(*) FROM public.api_keys), (SELECT count(*) FROM public.scan_jobs)')
[[ $fresh_counts == '0|0|0|0' ]]

if (( $# == 5 )); then
    assert_version 1.0.0-alpha.1 "$5"
else
    assert_version "$2" "$3"
fi
html=$(http --fail http://127.0.0.1:8080/)
asset=$(sed -nE 's/.*<script[^>]*src="(\/assets\/[^"]+\.js)".*/\1/p' <<<"$html")
[[ $html == *'<div id="root">'* && -n $asset ]]
http --fail -D - --output /dev/null "http://127.0.0.1:8080$asset" |
    awk 'tolower($0) ~ /^content-type: .*javascript/ {found=1} END {exit !found}'

echo "Create and use the first API key"
key_output=$(runuser -u scanorama -- scanorama --config /etc/scanorama/config.yaml apikeys create --name "package smoke test")
api_key=$(sed -n 's/^Full Key: //p' <<<"$key_output")
unset key_output
[[ $api_key =~ ^sk_[a-zA-Z0-9_]+$ ]]
stored_key=$(api_key_id)
[[ -n $stored_key ]]
sed -i -E 's/^  auth_enabled: false/  auth_enabled: true/' /etc/scanorama/config.yaml
systemctl restart scanorama.service
wait_for_service
status=$(http --output /dev/null --write-out '%{http_code}' http://127.0.0.1:8080/api/v1/hosts)
[[ $status == 401 ]]
check_authenticated_request

config_checksum=$(sha256sum /etc/scanorama/config.yaml)
config_checksum=${config_checksum%% *}
env_checksum=$(sha256sum /etc/scanorama/env)
env_checksum=${env_checksum%% *}
migrations=$(scanorama_sql 'SELECT id, name, checksum, applied_at FROM public.schema_migrations ORDER BY id')

if (( $# == 5 )); then
    echo "Upgrade the installed alpha.1 package with a populated database"
    sample_network=$(scanorama_sql "INSERT INTO public.networks (name, cidr, is_active, scan_enabled)
                      VALUES ('package smoke test', '192.0.2.0/24', false, false) RETURNING id")
    [[ -n $sample_network ]]
    systemctl stop scanorama.service
    case "$1" in
        *.deb) apt-get install -y "$1" ;;
        *.rpm) dnf -y upgrade "$1" ;;
    esac
    systemctl start scanorama.service
    wait_for_service
    assert_version "$2" "$3"
    check_authenticated_request
    actual_db_identity=$(database_identity)
    actual_key=$(api_key_id)
    actual_network=$(scanorama_sql "SELECT id FROM public.networks
                     WHERE name = 'package smoke test' AND cidr = '192.0.2.0/24' AND NOT is_active AND NOT scan_enabled")
    [[ $actual_db_identity == "$db_identity" && $actual_key == "$stored_key" && $actual_network == "$sample_network" ]]
    upgraded_migrations=$(scanorama_sql 'SELECT id, name, checksum, applied_at FROM public.schema_migrations ORDER BY id')
    [[ $upgraded_migrations == "$migrations" || $upgraded_migrations == "$migrations"$'\n'* ]]
    migrations=$upgraded_migrations
    printf '%s  /etc/scanorama/config.yaml\n' "$config_checksum" | sha256sum --check --status
    printf '%s  /etc/scanorama/env\n' "$env_checksum" | sha256sum --check --status
fi
actual_migrations=$(scanorama_sql 'SELECT name, checksum FROM public.schema_migrations ORDER BY id')
[[ $actual_migrations == "$expected_migrations" ]]
invocation=$(service_invocation)

echo "Reinstall and run setup again"
case "$1" in
    *.deb) apt-get install -y --reinstall "$1" ;;
    *.rpm) dnf -y reinstall "$1" ;;
esac
runuser -u postgres -- scanorama setup
wait_for_service
new_invocation=$(service_invocation)
[[ $new_invocation != "$invocation" ]]
assert_metadata /etc/scanorama/config.yaml 'root:scanorama 640'
assert_metadata /etc/scanorama/env 'root:root 600'
printf '%s  /etc/scanorama/config.yaml\n' "$config_checksum" | sha256sum --check --status
check_authenticated_request
unset api_key

echo "Remove the package and verify retained data"
case "$1" in
    *.deb)
        apt-get remove -y scanorama
        printf '%s  /etc/scanorama/config.yaml\n' "$config_checksum" | sha256sum --check --status
        ;;
    *.rpm)
        dnf -y remove --noautoremove scanorama
        printf '%s  /etc/scanorama/config.yaml.rpmsave\n' "$config_checksum" | sha256sum --check --status
        ;;
esac
[[ ! -e /usr/bin/scanorama && ! -e /usr/lib/systemd/system/scanorama.service ]]
assert_service_removed
printf '%s  /etc/scanorama/env\n' "$env_checksum" | sha256sum --check --status
assert_metadata /var/lib/scanorama 'scanorama:scanorama 755'
actual_account=$(getent passwd | awk -F: '$1 == "scanorama"')
actual_group=$(getent group | awk -F: '$1 == "scanorama"')
actual_db_identity=$(database_identity)
actual_migrations=$(scanorama_sql 'SELECT id, name, checksum, applied_at FROM public.schema_migrations ORDER BY id')
actual_key=$(api_key_id)
key_count=$(scanorama_sql 'SELECT count(*) FROM public.api_keys')
[[ $actual_account == "$account" && $actual_group == "$group" ]]
[[ $actual_db_identity == "$db_identity" && $actual_migrations == "$migrations" ]]
[[ $actual_key == "$stored_key" && $key_count == 1 ]]
assert_clean_journal
echo "Package install, reinstall, and removal checks passed"
