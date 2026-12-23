#!/usr/bin/env bash
# Exercise the installer and package hooks in a disposable Linux filesystem.
# Only deploy/ is mounted, read-only. No real daemon or database is started.
set -euo pipefail

deploy=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
docker run --rm -i --network none -v "$deploy:/deploy:ro" golang:1.27 bash -eu <<'CONTAINER'
set -o pipefail
# The installer expects systemd. Keep its commands inside this test container.
cd /deploy

# An offline systemctl may fail or succeed without reporting unit properties.
# Test the real drop-in paths without sending any credential to the test log.
check_offline_key() {
    sh -x ensure-secret-key.sh /tmp/test-env scanorama.service >/tmp/helper-log 2>&1
    if grep -Eq '[[:xdigit:]]{64}' /tmp/helper-log; then exit 1; fi
    test ! -e /tmp/test-env
}
mkdir -p "/tmp/managed files"
printf 'SCANORAMA_SECRET_KEY=%064d\n' 1 > "/tmp/managed files/credentials"
for result in false true; do
    ln -sf "/bin/$result" /usr/local/bin/systemctl
    for base in /etc /run /usr/lib; do
        dir="$base/systemd/system/scanorama.service.d"
        mkdir -p "$dir"
        printf '[Service]\nEnvironment=OTHER=value "SCANORAMA_SECRET_KEY=%064d"\n' 2 > "$dir/test.conf"
        check_offline_key
        printf '[Service]\nEnvironmentFile="-/tmp/managed files/*"\n' > "$dir/test.conf"
        check_offline_key
        printf '[Service]\n# Environment=SCANORAMA_SECRET_KEY=ignored\nEnvironment=OTHER=value\n' > "$dir/test.conf"
        sh ensure-secret-key.sh /tmp/test-env scanorama.service
        grep -Eq '^SCANORAMA_SECRET_KEY=[0-9a-f]{64}$' /tmp/test-env
        rm /tmp/test-env "$dir/test.conf"
    done
done

./install.sh /bin/true
env_file=/etc/scanorama/env
grep -Eq '^SCANORAMA_SECRET_KEY=[0-9a-f]{64}$' "$env_file"
test "$(stat -c '%a' "$env_file")" = 600
cp -p "$env_file" /tmp/original-env
# nfpm normally installs this helper before invoking postinstall.
install -Dm0644 ensure-secret-key.sh /usr/lib/scanorama/ensure-secret-key.sh
state=/var/lib/scanorama/products.d
admin=/etc/scanorama/products.d
test ! -e "$state"
test ! -e "$admin"
install -d -m 0700 -o scanorama -g scanorama "$state"
install -d -m 0750 -g scanorama "$admin"
install -m 0600 -o scanorama -g scanorama /dev/null "$state/catalog.json"
cat > "$state/catalog.json" <<'JSON'
{"format":1,"generation":1,"rules":[{"id":"local-demo","yaml":"schema_version: 1\nkind: product\nid: local-demo\nmanufacturer: Example\nname: Demo\nprovenance: Synthetic\nrules: [{signal: http_title, operator: exact, pattern: Demo, strength: strong}]"}],"previous":[]}
JSON
echo '{"rules":[]}' > "$admin/catalog.json"

shopt -s dotglob
snapshot() {
    stat -c '%n %u:%g %a' "$state" "$admin" "$state"/* "$admin"/*
    sha256sum "$state"/* "$admin"/*
}
snapshot > /tmp/before
check() {
    cmp -s /tmp/original-env "$env_file"
    snapshot | diff -u /tmp/before -
}

./install.sh /bin/false
cmp /bin/false /usr/bin/scanorama
check
# Native dpkg and rpm arguments for upgrade and removal.
for package in deb rpm; do
    if [ "$package" = deb ]; then
        ./packaging/postinstall.sh configure
        check
        ./packaging/preremove.sh upgrade
        ./packaging/postinstall.sh configure 1.0
        ./packaging/postremove.sh upgrade
        check
        ./packaging/preremove.sh remove
        ./packaging/postremove.sh remove
    else
        ./packaging/postinstall.sh 1
        check
        ./packaging/postinstall.sh 2
        ./packaging/preremove.sh 1
        ./packaging/postremove.sh 1
        check
        ./packaging/preremove.sh 0
        ./packaging/postremove.sh 0
    fi
    check
done
echo "Credential key, catalog contents, ownership and modes preserved"
CONTAINER
