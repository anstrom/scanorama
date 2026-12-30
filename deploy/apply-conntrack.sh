#!/bin/sh
# Apply the packaged sysctl as a floor. No module loading, no unguarded
# sysctl --system, and no changes to other kernel settings. The optional
# root lets deploy tests use a fixture instead of the running kernel.
set -eu

root=${1:-}
limit="$root/proc/sys/net/netfilter/nf_conntrack_max"
config="$root/usr/lib/scanorama/sysctl.d/40-scanorama.conf"

[ ! -e "$root/etc/scanorama/disable-conntrack-tuning" ] || exit 0
[ -r "$limit" ] && [ -r "$config" ] || exit 0

# Read just this key. Never execute a config file as shell code.
floor=$(awk '$1 == "net.netfilter.nf_conntrack_max" && $2 == "=" {print $3}' "$config") || exit 0
case "$floor" in ''|*[!0-9]*) exit 0 ;; esac
IFS= read -r current < "$limit" || exit 0
case "$current" in ''|*[!0-9]*) exit 0 ;; esac
[ "$current" -lt "$floor" ] || exit 0

if ! printf '%s\n' "$floor" > "$limit"; then
  echo "warning: could not raise the connection tracking limit. Parallel scans may drop packets." >&2
fi
exit 0
