#!/usr/bin/env bash
# Fetch the upstream archive, then compare it with the committed extract.
set -euo pipefail

commit="${1:?give a full upstream commit SHA}"
shift
if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]]; then
  echo "give a full upstream commit SHA" >&2
  exit 1
fi

# Finish the download and validate the archive before allowing a snapshot write.
# On macOS, curl --retry can report success after a download fails.
snapshot="$(curl -fsSL --proto '=https' --max-time 180 \
  "https://codeload.github.com/littlebyteorg/appledb/tar.gz/$commit" |
  python3 -B scripts/appledb/generate.py extract "$commit")"
python3 -B scripts/appledb/generate.py refresh "$@" <<<"$snapshot"
