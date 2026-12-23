#!/bin/bash

# Tests the git hooks in a scratch repository, with make, npm and npx replaced
# by stubs that record their calls.

set -euo pipefail

repo=$(git rev-parse --show-toplevel)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# A hook that runs this script exports these; they would redirect the git calls.
unset GIT_DIR GIT_INDEX_FILE GIT_WORK_TREE GIT_PREFIX
export GIT_CONFIG_GLOBAL=/dev/null GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com
failures=0

check() { # check NAME EXPECTED ACTUAL
    if [ "$2" = "$3" ]; then
        echo "ok   $1"
    else
        echo "FAIL $1"
        echo "       expected: $2"
        echo "       actual:   $3"
        failures=$((failures + 1))
    fi
}

mkdir "$tmp/bin"
export FAIL='' CALLS=$tmp/calls PATH=$tmp/bin:$PATH
for tool in make npm npx; do
    printf '#!/bin/sh\necho "%s $*" >>"$CALLS"\n[ "$FAIL" != "%s $*" ]\n' "$tool" "$tool" >"$tmp/bin/$tool"
    chmod +x "$tmp/bin/$tool"
done

# A main checkout with origin/main, and a worktree with its own hooks.
main=$tmp/main
wt=$tmp/wt
git init -q -b main "$main"
mkdir -p "$main/.githooks" "$main/frontend/src/api" "$main/docs/swagger"
cp "$repo"/.githooks/* "$main/.githooks/"
mkdir "$main/scripts"
cp "$repo/scripts/check-subject.sh" "$main/scripts/" # commit-msg calls it
touch "$main/frontend/src/api/types.ts" "$main/docs/swagger/swagger.json"
touch "$main/frontend/a.ts" "$main/docs/a.md" "$main/a.go" "$main/README.md"
git -C "$main" add -A
git -C "$main" commit -qm "chore: start"
git -C "$main" update-ref refs/remotes/origin/main HEAD
git -C "$main" worktree add -q -b topic "$wt"

zero=0000000000000000000000000000000000000000

# pre_push LOCAL_OID...: runs the hook for these refs. Prints the areas checked
# and, when the hook refuses the push, "refused".
remote_ref=refs/heads/x
pre_push() {
    local refused=
    : >"$CALLS"
    (cd "$wt" && "$main/.githooks/pre-push" origin url) >/dev/null < <(
        for oid in "$@"; do echo "refs/heads/x $oid $remote_ref $zero"; done
    ) || refused=refused
    { sed -E 's/.*test-unit.*/backend/; s/^np.*/frontend/; s/^make docs$/docs/' "$CALLS" | sort -u
      echo "$refused"; } | sed '/^$/d' | paste -sd, -
}

# commit FILE...: a commit on top of origin/main that changes the files.
commit() {
    git -C "$wt" checkout -q --detach origin/main
    for f in "$@"; do
        mkdir -p "$wt/$(dirname "$f")"
        echo change >>"$wt/$f"
    done
    git -C "$wt" add -A
    git -C "$wt" commit -qm "chore: change"
    git -C "$wt" rev-parse HEAD
}

check "deletion only" "" "$(pre_push $zero)"
check "Go change" "backend,docs" "$(pre_push "$(commit a.go)")"
check "frontend change" "frontend" "$(pre_push "$(commit frontend/a.ts)")"
check "generated types change" "docs,frontend" "$(pre_push "$(commit frontend/src/api/types.ts)")"
check "shipped config change" "backend" "$(pre_push "$(commit deploy/config.example.yaml)")"
check "test data change" "backend" "$(pre_push "$(commit internal/x/testdata/a.json)")"
check "deploy script change" "backend" "$(pre_push "$(commit deploy/a.sh)")"
check "fixture shared with a Go test" "backend,frontend" \
    "$(pre_push "$(commit frontend/src/test/fixtures/activity-messages.json)")"
check "non-ASCII name" "backend,docs" "$(pre_push "$(commit internal/é.go)")"
check "README change" "" "$(pre_push "$(commit README.md)")"
check "hook change runs everything" "backend,docs,frontend" "$(pre_push "$(commit .githooks/x)")"
check "deletion plus a Go change" "backend,docs" "$(pre_push $zero "$(commit a.go)")"
check "two refs" "backend,docs,frontend" "$(pre_push "$(commit a.go)" "$(commit frontend/a.ts)")"

readme=$(commit README.md)
remote_ref=refs/tags/v1
check "tag runs everything" "backend,docs,frontend" "$(pre_push "$readme")"
remote_ref=refs/heads/x

for call in "make --no-print-directory test-unit:a.go:backend" "npm run lint --silent:frontend/a.ts:frontend" \
    "npm run build --silent:frontend/a.ts:frontend" "npx vitest run --reporter=dot:frontend/a.ts:frontend" \
    "make docs:docs/a.md:docs"; do
    IFS=: read -r FAIL file area <<<"$call"
    check "refuses when '$FAIL' fails" "$area,refused" "$(pre_push "$(commit "$file")")"
done
FAIL=''

first=$(commit a.go)
echo x >>"$wt/README.md"
git -C "$wt" commit -qam "docs: later commit"
check "earlier commit on the branch counts" "backend,docs" "$(pre_push "$(git -C "$wt" rev-parse HEAD)")"

git -C "$main" update-ref -d refs/remotes/origin/main
check "no origin/main runs everything" "backend,docs,frontend" "$(pre_push "$first")"
git -C "$main" update-ref refs/remotes/origin/main main

# core.hooksPath points at the main checkout; the worktree's own hook must run.
git -C "$main" config core.hooksPath "$main/.githooks"
git -C "$wt" checkout -q topic
printf '#!/bin/sh\necho worktree >>"$CALLS"\n' >"$wt/.githooks/pre-commit"
: >"$CALLS"
git -C "$wt" commit -qam "chore: own hook"
check "worktree runs its own pre-commit" "worktree" "$(cat "$CALLS")"
printf '#!/bin/sh\necho worktree >>"$CALLS"\n' >"$wt/.githooks/commit-msg"
: >"$CALLS"
(cd "$wt" && "$main/.githooks/commit-msg" /dev/null)
check "worktree runs its own commit-msg" "worktree" "$(cat "$CALLS")"
printf '#!/bin/sh\ncat >>"$CALLS"\n' >"$wt/.githooks/pre-push"
check "worktree runs its own pre-push, with stdin" "refs/heads/x $first refs/heads/x $zero" "$(pre_push "$first")"

[ "$failures" -eq 0 ] || exit 1
