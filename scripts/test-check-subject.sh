#!/bin/bash

# Tests check-subject.sh and the commit-msg hook.

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
msg=$(mktemp)
trap 'rm -f "$msg"' EXIT
failures=0

expect() { # expect pass|fail TITLE|HOOK SUBJECT
    local got=pass
    if [ "$2" = HOOK ]; then
        printf '%b\n' "$3" >"$msg"
        .githooks/commit-msg "$msg" 2>/dev/null || got=fail
    else
        scripts/check-subject.sh "$3" 2>/dev/null || got=fail
    fi
    if [ "$got" != "$1" ]; then
        echo "FAIL $2 expected $1: $3"
        failures=$((failures + 1))
    fi
}

expect pass TITLE "feat(deploy): nfpm deb/rpm packaging"
expect pass TITLE "ci: add nightly scan job"
expect pass TITLE "fix(api/handlers): return 400 on bad input"
expect pass TITLE "refactor(db)!: drop the legacy table"
expect pass TITLE "chore(deps): lock file maintenance"
expect fail TITLE "Accept charset parameters on JSON requests"
expect fail TITLE "Fix(api): capital type"
expect fail TITLE "fix(API): capital scope"
expect fail TITLE "fix(#123): ticket as scope"
expect fail TITLE "fix(123): ticket number as scope"
expect fail TITLE 'Revert "fix(api): return 400"'
expect fail TITLE "fix(api) missing colon"
expect fail TITLE "fix(api):missing space"
expect fail TITLE "fix(api): "
expect fail TITLE "feature(api): unknown type"
expect fail TITLE "fixup! fix(api): return 400"
expect fail TITLE ""
expect pass HOOK "fix(api): return 400\n\nBody text."
expect pass HOOK "fixup! fix(api): return 400"
expect pass HOOK 'Revert "fix(api): return 400"'
expect pass HOOK 'Reapply "fix(api): return 400"'
expect pass HOOK "Merge branch 'main' into topic"
expect pass HOOK "\n# comment\nfix(api): return 400"
expect fail HOOK "Merge duplicate hosts"
expect fail HOOK "#123: return 400"
expect fail HOOK "#123: return 400\n\nfix(api): in the body"
expect fail HOOK "Return 400\n\nfix(api): in the body"

[ "$failures" -eq 0 ] || exit 1
echo "check-subject.sh and commit-msg: all cases pass"
