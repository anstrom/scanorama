#!/bin/bash

# Fails when a file that `make docs` writes differs from the last commit, is
# missing or is new. git diff alone doesn't show new files, and without HEAD it
# misses staged changes, which a push leaves behind.

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
paths=(docs/swagger 'frontend/src/api/generated*')

drift=0
git diff --exit-code HEAD -- "${paths[@]}" || drift=1

new=$(git ls-files --others --exclude-standard -- "${paths[@]}")
if [[ -n $new ]]; then
    echo "New generated files:"
    echo "$new"
    drift=1
fi

if [[ $drift -ne 0 ]]; then
    echo ""
    echo "The API documentation or client is out of sync with the code."
    echo "Run 'make docs' and commit what changed under:"
    printf '  %s\n' "${paths[@]}"
fi
exit "$drift"
