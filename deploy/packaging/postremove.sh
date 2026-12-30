#!/bin/sh
#
# nfpm postremove: reload systemd after unit removal. The scanorama user, its
# data in /var/lib/scanorama, and /etc/scanorama/config.yaml are intentionally
# left in place so an uninstall does not destroy scan history or configuration.
set -e

# The package owns the rule, helper, unit and sysctl file. Leave the live
# limit alone, since lowering it could drop packets or undo a local change.
if command -v udevadm >/dev/null 2>&1; then
  udevadm control --reload-rules || true
fi

if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload >/dev/null 2>&1 || true
fi

exit 0
