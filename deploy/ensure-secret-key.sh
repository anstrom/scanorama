#!/bin/sh
# Create the systemd EnvironmentFile or extend it without evaluating its contents.
# Also used with a private, per-user file by make dev.
set +x
set -eu
umask 077
file=$1
unit=${2:-}

# Check read-only first. A managed file with an assignment (even an invalid
# one) must not need write access or a mode change. Fail on grep I/O errors.
keep_existing_key() {
  [ -f "$1" ] || return 0
  if grep -Eq '^[[:space:]]*(export[[:space:]]+)?SCANORAMA_SECRET_KEY[[:space:]]*=' "$1"; then
    exit 0
  elif [ "$?" -ne 1 ]; then
    exit 1
  fi
}

# EnvironmentFile accepts optional paths (-) and globs. Keep spaces intact.
check_env_files() {
  IFS=''
  while read -r entry; do
    [ "$entry" != key ] || exit 0
    path=${entry% (ignore_errors=*)}
    path=${path#EnvironmentFiles=}
    for source in ${path#-}; do
      keep_existing_key "$source"
    done
  done <<FILES
$1
FILES
}

# Read drop-ins without evaluating their contents. Emit only a marker for
# inline assignments and the paths of referenced files, never the key.
check_drop_in() {
  settings=$(awk '
    /^[[:space:]]*([#;]|$)/ { next }
    {
      $0 = pending $0
      if (sub(/\\$/, "")) { pending = $0 " "; next }
      pending = ""
    }
    /^[[:space:]]*\[/ { service = ($0 ~ /^[[:space:]]*\[Service\][[:space:]]*$/); next }
    !service { next }
    sub(/^[[:space:]]*Environment[[:space:]]*=[[:space:]]*/, "") {
      if (/(^|[[:space:]"\047])SCANORAMA_SECRET_KEY[[:space:]]*=/) { print "key"; exit }
      next
    }
    sub(/^[[:space:]]*EnvironmentFile[[:space:]]*=[[:space:]]*/, "") {
      sub(/[[:space:]]+$/, "")
      sub(/^["\047]/, "")
      sub(/^-/, "")
      sub(/^["\047]/, "")
      sub(/["\047]$/, "")
      if (/^\//) print
    }
  ' "$1")
  check_env_files "$settings"
}

keep_existing_key "$file"

# EnvironmentFile overrides Environment, even when the latter comes from a
# drop-in. Ask the reloaded unit about both, without printing its environment.
# make dev has no unit. Package installation can also run offline.
if [ -n "$unit" ] && command -v systemctl >/dev/null 2>&1; then
  if systemctl show -p Environment --value "$unit" 2>/dev/null |
      grep -Eq '(^|^Environment=|[[:space:]"])SCANORAMA_SECRET_KEY='; then
    exit 0
  fi
  # systemctl lists each path followed by " (ignore_errors=yes|no)".
  files=$(systemctl show -p EnvironmentFiles --value "$unit" 2>/dev/null || true)
  check_env_files "$files"
fi

# The manager may be unreachable or return no properties inside a chroot.
if [ -n "$unit" ]; then
  for base in /etc /run /usr/lib; do
    for conf in "$base/systemd/system/$unit.d/"*.conf; do
      [ -f "$conf" ] || continue
      check_drop_in "$conf"
    done
  done
fi

exec 3>>"$file"
# Serialize concurrent installers on Linux. macOS development lacks flock.
if command -v flock >/dev/null 2>&1; then
  flock -x 3
fi
keep_existing_key "$file"
chmod 0600 "$file"

key=$(od -An -v -N32 -tx1 /dev/urandom | tr -d '[:space:]')
[ "${#key}" -eq 64 ] || exit 1
# Separate the assignment even when the previous line lacks its final newline.
if [ -s "$file" ]; then
  printf '\n' >&3
fi
printf 'SCANORAMA_SECRET_KEY=%s\n' "$key" >&3
