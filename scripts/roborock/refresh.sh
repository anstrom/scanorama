#!/usr/bin/env bash
# Downloads python-roborock's model list at a commit and compares it with the
# committed extract: refresh.sh <full-sha> [--check]. Without --check it also
# updates the extract.
set -euo pipefail

commit="${1:?give a full upstream commit SHA}"
shift
if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]]; then
  echo "give a full upstream commit SHA" >&2
  exit 1
fi

# No --retry: with it, curl 8.14.1 of macOS reports success after a failed download.
source="$(curl -fsSL --proto '=https' --max-time 30 \
  "https://raw.githubusercontent.com/Python-roborock/python-roborock/$commit/roborock/const.py")"
python3 -B scripts/roborock/generate.py refresh "$commit" "$@" <<<"$source"
