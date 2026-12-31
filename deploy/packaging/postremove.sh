#!/bin/sh
#
# nfpm postremove: reload systemd after unit removal. Leave the service account,
# database, state and generated env file alone. The package manager handles
# config.yaml according to its conffile rules.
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
