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

# Record the exact grant on each install and upgrade without changing file capabilities.
mkdir /tmp/bin
export PATH="/tmp/bin:$PATH"
ln -s /bin/false /tmp/bin/nmap
cat > /tmp/bin/setcap <<'STUB'
#!/bin/sh
printf '%s\n' "$@" >> /tmp/setcap-args
STUB
chmod +x /tmp/bin/setcap
caps=cap_net_raw,cap_net_admin,cap_net_bind_service+eip
check_install() {
    : > /tmp/setcap-args
    rm -f /tmp/reloaded
    "$@"
    printf '%s\n' "$caps" /tmp/bin/nmap | diff -u - /tmp/setcap-args
}

check_install ./install.sh /bin/true
env_file=/etc/scanorama/env
grep -Eq '^SCANORAMA_SECRET_KEY=[0-9a-f]{64}$' "$env_file"
test "$(stat -c '%a' "$env_file")" = 600
cp -p "$env_file" /tmp/original-env
# nfpm normally installs these helpers before invoking postinstall.
install -Dm0644 ensure-secret-key.sh /usr/lib/scanorama/ensure-secret-key.sh
install -Dm0644 set-nmap-capabilities.sh /usr/lib/scanorama/set-nmap-capabilities.sh
state=/var/lib/scanorama/products.d
admin=/etc/scanorama/products.d
test ! -e "$state"
test ! -e "$admin"
install -d -m 0700 -o scanorama -g scanorama "$state"
install -d -m 0750 -g scanorama "$admin"
install -m 0600 -o scanorama -g scanorama /dev/null "$state/rules.json"
echo '{"format":2,"generation":1,"rules":[],"previous":[]}' > "$state/rules.json"
echo '{"format":2,"rules":[]}' > "$admin/rules.json"
# Package hooks must also leave unrecognized files alone.
echo 'opaque' > "$state/catalog.json"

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

check_install ./install.sh /bin/false
cmp /bin/false /usr/bin/scanorama
check
# Native dpkg and rpm arguments for upgrade and removal.
for package in deb rpm; do
    if [ "$package" = deb ]; then
        check_install ./packaging/postinstall.sh configure
        check
        ./packaging/preremove.sh upgrade
        check_install ./packaging/postinstall.sh configure 1.0
        ./packaging/postremove.sh upgrade
        check
        ./packaging/preremove.sh remove
        ./packaging/postremove.sh remove
    else
        check_install ./packaging/postinstall.sh 1
        check
        check_install ./packaging/postinstall.sh 2
        ./packaging/preremove.sh 1
        ./packaging/postremove.sh 1
        check
        ./packaging/preremove.sh 0
        ./packaging/postremove.sh 0
    fi
    check
done

# A systemd drop-in can retain the old bounding set across upgrades.
cat > /tmp/bin/systemctl <<'STUB'
#!/bin/sh
case "$*" in
    daemon-reload) touch /tmp/reloaded ;;
    "show -p CapabilityBoundingSet --all scanorama.service")
        test -f /tmp/reloaded || exit 1
        printf 'CapabilityBoundingSet=%s\n' "$TEST_BOUNDING_SET" ;;
esac
STUB
chmod +x /tmp/bin/systemctl
export TEST_BOUNDING_SET="CAP_NET_RAW CAP_NET_ADMIN"
check_restricted() {
    caps=cap_net_raw,cap_net_admin+eip check_install "$@" 2>/tmp/warnings
    grep -F 'CAP_NET_BIND_SERVICE' /tmp/warnings | grep -F 'CapabilityBoundingSet'
}
check_restricted ./install.sh /bin/true
check_restricted ./packaging/postinstall.sh configure 1.0
check_restricted ./packaging/postinstall.sh 2
export TEST_BOUNDING_SET=""
check_restricted ./packaging/postinstall.sh 2
export TEST_BOUNDING_SET="cap_net_bind_service cap_net_admin cap_net_raw"
check_install ./packaging/postinstall.sh 2

rm /tmp/bin/nmap
./install.sh /bin/true 2>/tmp/warnings
grep -F "setcap $caps \"\$(command -v nmap)\"" /tmp/warnings
echo "Credential key, catalog contents, ownership and modes preserved"
CONTAINER
