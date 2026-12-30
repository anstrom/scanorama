#!/usr/bin/env bash
#
# Scanorama bare-metal installer: binary + systemd unit + production layout.
#
# Use this from a source checkout (`make dist && sudo make install` calls it)
# or a release tarball (no .deb/.rpm). It is
# idempotent — safe to re-run to upgrade the binary or unit in place.
#
# Usage:
#   sudo ./deploy/install.sh [/path/to/scanorama]
#
# If the binary path is omitted, the script looks next to itself and in the
# current directory.
set -euo pipefail

BIN_DST="/usr/bin/scanorama"
UNIT_DST="/etc/systemd/system/scanorama.service"
CONF_DIR="/etc/scanorama"
CONF_FILE="${CONF_DIR}/config.yaml"
STATE_DIR="/var/lib/scanorama"
SVC_USER="scanorama"
SVC_GROUP="scanorama"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BINARY_SRC="${1:-}"

die() { echo "error: $*" >&2; exit 1; }
info() { echo "==> $*"; }

[ "$(id -u)" -eq 0 ] || die "must run as root (try: sudo $0)"

# Locate the binary: explicit arg, alongside the script, or in the cwd.
if [ -z "${BINARY_SRC}" ]; then
  for candidate in "${SCRIPT_DIR}/scanorama" "${SCRIPT_DIR}/../scanorama" "./scanorama"; do
    if [ -x "${candidate}" ]; then BINARY_SRC="${candidate}"; break; fi
  done
fi
[ -n "${BINARY_SRC}" ] && [ -x "${BINARY_SRC}" ] || \
  die "scanorama binary not found; pass its path: $0 /path/to/scanorama"

command -v nmap >/dev/null 2>&1 || \
  echo "warning: nmap not found on PATH — install it before scanning (e.g. apt-get install nmap)" >&2

info "Creating ${SVC_USER} system user and group"
getent group "${SVC_GROUP}" >/dev/null || groupadd --system "${SVC_GROUP}"
getent passwd "${SVC_USER}" >/dev/null || useradd --system --gid "${SVC_GROUP}" \
  --home-dir "${STATE_DIR}" --shell /usr/sbin/nologin --comment "Scanorama daemon" "${SVC_USER}"

info "Creating directories"
install -d -o "${SVC_USER}" -g "${SVC_GROUP}" -m 0755 "${STATE_DIR}"
install -d -o root -g root -m 0755 "${CONF_DIR}"

info "Installing binary -> ${BIN_DST}"
install -o root -g root -m 0755 "${BINARY_SRC}" "${BIN_DST}"

info "Installing systemd unit -> ${UNIT_DST}"
install -o root -g root -m 0644 "${SCRIPT_DIR}/scanorama.service" "${UNIT_DST}"

info "Checking connection tracking capacity"
install -D -m 0644 "${SCRIPT_DIR}/scanorama-conntrack.service" /usr/lib/systemd/system/scanorama-conntrack.service
install -D -m 0644 "${SCRIPT_DIR}/40-scanorama-conntrack.rules" /usr/lib/udev/rules.d/40-scanorama-conntrack.rules
install -D -m 0644 "${SCRIPT_DIR}/sysctl.d/40-scanorama.conf" /usr/lib/scanorama/sysctl.d/40-scanorama.conf
install -D -m 0644 "${SCRIPT_DIR}/apply-conntrack.sh" /usr/lib/scanorama/apply-conntrack.sh
if command -v udevadm >/dev/null 2>&1; then
  udevadm control --reload-rules || true
fi
sh /usr/lib/scanorama/apply-conntrack.sh || true

if [ ! -f "${CONF_FILE}" ]; then
  info "Installing default config -> ${CONF_FILE}"
  install -o root -g "${SVC_GROUP}" -m 0640 "${SCRIPT_DIR}/config.example.yaml" "${CONF_FILE}"
else
  info "Keeping existing config ${CONF_FILE}"
fi

if command -v systemctl >/dev/null 2>&1; then
  info "Reloading systemd"
  systemctl daemon-reload
fi

info "Setting nmap network capabilities"
sh "${SCRIPT_DIR}/set-nmap-capabilities.sh"
sh "${SCRIPT_DIR}/ensure-secret-key.sh" "${CONF_DIR}/env" scanorama.service

# Bootstrap the database via peer auth (the scanorama role authenticates as the
# scanorama OS user over the local socket — no password). Needs a running local
# PostgreSQL; if absent, print the manual steps instead of failing.
if command -v runuser >/dev/null 2>&1 && getent passwd postgres >/dev/null 2>&1 \
   && runuser -u postgres -- "${BIN_DST}" setup; then
  info "Enabling and (re)starting the service"
  systemctl enable scanorama
  # restart, not start: on an upgrade the running daemon must pick up the new binary.
  systemctl restart scanorama
  cat <<EOF

Scanorama installed and started. Check it with:
  systemctl status scanorama
EOF
else
  cat <<EOF

Scanorama installed, but the database was not bootstrapped (PostgreSQL not found
or not running). Once a local PostgreSQL is running, finish with:
  sudo -u postgres ${BIN_DST} setup
  sudo systemctl enable scanorama && sudo systemctl restart scanorama
EOF
fi
