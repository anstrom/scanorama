#!/usr/bin/env bash
# Exercise the installer and package hooks in a disposable Linux filesystem.
# Only deploy/ is mounted, read-only. No real daemon or database is started.
set -euo pipefail

deploy=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
docker run --rm -i --network none -v "$deploy:/deploy:ro" golang:1.27 bash -eu <<'CONTAINER'
set -o pipefail
# The installer expects systemd. Keep its commands inside this test container.
ln -s /bin/true /usr/local/bin/systemctl
cd /deploy
./install.sh /bin/true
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
echo "Catalog contents, ownership and modes preserved"
CONTAINER
