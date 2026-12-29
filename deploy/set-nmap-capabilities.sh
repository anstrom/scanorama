#!/bin/sh
# Run after daemon-reload so systemd includes any local drop-ins. Linux can
# reject exec of an effective-capability binary if the unit masks a file grant.
set -eu

caps=cap_net_raw,cap_net_admin,cap_net_bind_service+eip
# Keep the property name to distinguish an empty set from an unavailable unit.
if bounding=$(systemctl show -p CapabilityBoundingSet --all scanorama.service 2>/dev/null) &&
   [ -n "$bounding" ] &&
   ! printf '%s\n' "$bounding" | grep -iqw cap_net_bind_service; then
  caps=cap_net_raw,cap_net_admin+eip
  echo "warning: keeping nmap's previous capabilities so scanorama.service can start nmap." >&2
  echo "Add CAP_NET_BIND_SERVICE to CapabilityBoundingSet, reload systemd and rerun the installer for low ports." >&2
fi

if command -v setcap >/dev/null 2>&1 && command -v nmap >/dev/null 2>&1; then
  setcap "$caps" "$(command -v nmap)"
else
  echo "warning: setcap or nmap missing — to grant nmap its network capabilities, run:" >&2
  echo "         setcap $caps \"\$(command -v nmap)\"" >&2
fi
