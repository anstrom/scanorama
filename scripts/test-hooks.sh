#!/bin/bash

# Tests the git hooks in a scratch repository, with make, npm and npx replaced
# by stubs that record their calls.
# The single-quoted stub bodies expand when the stub runs, not here.
# shellcheck disable=SC2016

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
cp "$repo/scripts/check-subject.sh" "$repo/scripts/docs-drift.sh" "$main/scripts/" # the hooks call them
touch "$main/frontend/src/api/generated.ts" "$main/docs/swagger/swagger.json"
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
    { sed -E 's/.*test-unit.*/backend/; s/^np.*/frontend/; s/^make docs$/docs/; s/^make --no-print-directory model-codes-check$/model-codes/' "$CALLS" | sort -u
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
check "Go change" "backend,docs,model-codes" "$(pre_push "$(commit a.go)")"
check "frontend change" "frontend" "$(pre_push "$(commit frontend/a.ts)")"
check "Node version change" "frontend" "$(pre_push "$(commit .nvmrc)")"
check "generated client change" "docs,frontend,model-codes" "$(pre_push "$(commit frontend/src/api/generated.ts)")"
check "generator config change" "docs,frontend,model-codes" "$(pre_push "$(commit frontend/orval.config.ts)")"
check "shipped config change" "backend" "$(pre_push "$(commit deploy/config.example.yaml)")"
check "test data change" "backend" "$(pre_push "$(commit internal/x/testdata/a.json)")"
check "deploy script change" "backend" "$(pre_push "$(commit deploy/a.sh)")"
check "fixture shared with a Go test" "backend,frontend" \
    "$(pre_push "$(commit frontend/src/test/fixtures/activity-messages.json)")"
check "identity contract fixture" "backend,frontend" \
    "$(pre_push "$(commit test/fixtures/identity/a.json)")"
check "other fixture stays backend only" "backend" "$(pre_push "$(commit test/fixtures/a.json)")"
check "non-ASCII name" "backend,docs,model-codes" "$(pre_push "$(commit internal/é.go)")"
check "Roborock generator change" "docs,model-codes" "$(pre_push "$(commit scripts/roborock/generate.py)")"
check "AppleDB generator change" "docs,model-codes" "$(pre_push "$(commit scripts/appledb/generate.py)")"
check "shared generator change" "docs,model-codes" "$(pre_push "$(commit scripts/modelcodes.py)")"
check "generated AppleDB product change" "backend,docs,model-codes" \
    "$(pre_push "$(commit internal/identity/assets/catalog/hardware/apple-homepod-mini.yaml)")"
check "generated Roborock rule change" "backend,docs,model-codes" \
    "$(pre_push "$(commit internal/identity/assets/model-codes-roborock.yaml)")"
check "README change" "" "$(pre_push "$(commit README.md)")"
check "hook change runs everything" "backend,docs,frontend,model-codes" "$(pre_push "$(commit .githooks/x)")"
check "deletion plus a Go change" "backend,docs,model-codes" "$(pre_push $zero "$(commit a.go)")"
check "two refs" "backend,docs,frontend,model-codes" "$(pre_push "$(commit a.go)" "$(commit frontend/a.ts)")"

readme=$(commit README.md)
remote_ref=refs/tags/v1
check "tag runs everything" "backend,docs,frontend,model-codes" "$(pre_push "$readme")"
remote_ref=refs/heads/x

for call in "make --no-print-directory test-unit:a.go:backend" "npm run lint --silent:frontend/a.ts:frontend" \
    "npm run build --silent:frontend/a.ts:frontend" "npx vitest run --reporter=dot:frontend/a.ts:frontend" \
    "make docs:docs/a.md:docs,model-codes" "make --no-print-directory model-codes-check:scripts/roborock/products.json:model-codes"; do
    IFS=: read -r FAIL file area <<<"$call"
    check "refuses when '$FAIL' fails" "$area,refused" "$(pre_push "$(commit "$file")")"
done
FAIL=''

# drift COMMAND...: runs COMMAND in the worktree in place of make docs, then the hook.
drift() {
    local result
    git -C "$wt" checkout -q --detach origin/main
    (cd "$wt" && "$@")
    result=$(pre_push "$(git -C "$wt" rev-parse origin/main)")
    (cd "$wt" && rm -f docs/swagger/new.json frontend/src/api/generated.new.ts && git checkout -q HEAD -- .)
    echo "$result"
}
remote_ref=refs/tags/v1 # runs the drift check without a change to push
all="backend,docs,frontend,model-codes"
check "generated files as committed" "$all" "$(drift true)"
check "generated file changed" "$all,refused" "$(drift sh -c 'echo x >>frontend/src/api/generated.ts')"
check "generated file changed and staged" "$all,refused" \
    "$(drift sh -c 'echo x >>frontend/src/api/generated.ts && git add frontend/src/api/generated.ts')"
check "generated file missing" "$all,refused" "$(drift rm frontend/src/api/generated.ts)"
check "generated file added" "$all,refused" "$(drift touch frontend/src/api/generated.new.ts)"
check "Swagger file added" "$all,refused" "$(drift touch docs/swagger/new.json)"
remote_ref=refs/heads/x

first=$(commit a.go)
echo x >>"$wt/README.md"
git -C "$wt" commit -qam "docs: later commit"
check "earlier commit on the branch counts" "backend,docs,model-codes" "$(pre_push "$(git -C "$wt" rev-parse HEAD)")"

git -C "$main" update-ref -d refs/remotes/origin/main
check "no origin/main runs everything" "backend,docs,frontend,model-codes" "$(pre_push "$first")"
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

# pre-commit takes gofmt from the toolchain go.mod pins and also finds
# golangci-lint in Go's bin directory. go, gofmt and golangci-lint are stubs.
tools=$tmp/tools
gobin=$tmp/gopath/bin
mkdir -p "$tools" "$tmp/goroot/bin" "$gobin" "$tmp/sys"
for t in basename bash cat dirname env git grep sed; do
    ln -s "$(command -v "$t")" "$tmp/sys/$t"
done
# stub FILE BODY: an executable shell script.
stub() {
    printf '#!/bin/sh\n%s\n' "$2" >"$1"
    chmod +x "$1"
}
stub "$tools/go" 'case "$*" in
"env GOROOT") [ "$GOTOOLCHAIN" = go1.2.3 ] && echo "'"$tmp"'/goroot" ;;
"env GOBIN") echo "$STUB_GOBIN" ;;
"env GOPATH") echo "'"$tmp"'/gopath:/elsewhere" ;;
*) exit 1 ;;
esac'
stub "$tools/gofmt" 'echo path-gofmt >>"$CALLS"; echo bad.go'
stub "$tmp/goroot/bin/gofmt" 'echo "pinned-gofmt $*" >>"$CALLS"; printf "%s" "$UNFORMATTED"'
# The make stub runs the real lint script, as the lint target does.
stub "$tools/make" 'if [ "$*" = lint ]; then exec ./scripts/golangci-lint.sh run ./...; fi'

git -C "$main" checkout -q main
cp "$repo"/.githooks/* "$main/.githooks/"
cp "$repo/scripts/gofmt.sh" "$repo/scripts/golangci-lint.sh" "$main/scripts/"
mkdir -p "$main/.github/workflows"
cp "$repo/.github/workflows/main.yml" "$main/.github/workflows/"
printf 'module x\n\ngo 1.2.0\n\ntoolchain go1.2.3\n' >"$main/go.mod"

# pre_commit: runs the hook with only the stubs and basic tools on PATH. Prints
# the output, then the calls made and, when the hook fails, "refused".
pre_commit() {
    local refused=
    : >"$CALLS"
    (cd "$main" && PATH=$tools:$tmp/sys ./.githooks/pre-commit) >"$tmp/out" 2>&1 || refused=refused
    { cat "$CALLS"; echo "$refused"; } | sed '/^$/d' | paste -sd, -
}
export UNFORMATTED='' STUB_GOBIN=''
stub_lint() { stub "$1/golangci-lint" "echo $2 >>\"\$CALLS\""; }

stub_lint "$gobin" gopath-lint
check "pinned gofmt, not the one on PATH; lint found in GOPATH/bin" \
    "pinned-gofmt -s -l .,gopath-lint" "$(pre_commit)"
UNFORMATTED=$'a.go\n'
check "pinned gofmt's finding refuses the commit" "pinned-gofmt -s -l .,refused" "$(pre_commit)"
UNFORMATTED=''
mkdir "$tmp/gobin"
stub_lint "$tmp/gobin" gobin-lint
STUB_GOBIN=$tmp/gobin
check "lint found in GOBIN" "pinned-gofmt -s -l .,gobin-lint" "$(pre_commit)"
stub_lint "$tools" path-lint
check "lint on PATH comes first" "pinned-gofmt -s -l .,path-lint" "$(pre_commit)"
printf 'module x\n\ngo 1.2.3\n' >"$main/go.mod"
check "no toolchain line pins the go line" "pinned-gofmt -s -l .,path-lint" "$(pre_commit)"
printf 'module x\n' >"$main/go.mod"
check "neither line refuses without running any gofmt" "refused" "$(pre_commit)"
check "and says why" "no toolchain or go line read from go.mod: cannot tell which gofmt to run" \
    "$(grep 'cannot tell which gofmt' "$tmp/out")"
printf 'module x\n\ngo 1.2.0\n\ntoolchain go1.2.3\n' >"$main/go.mod"
rm "$tools/golangci-lint" "$tmp/gobin/golangci-lint" "$gobin/golangci-lint"
STUB_GOBIN=''
check "no golangci-lint refuses the commit" "pinned-gofmt -s -l .,refused" "$(pre_commit)"
version=$(sed -n '/golangci-lint-action/,/version:/s/^ *version: *\(v[0-9.]*\).*/\1/p' "$repo/.github/workflows/main.yml")
check "and says what to install" \
    "golangci-lint not found on PATH or in $gobin: run 'make dev-setup' to install $version" \
    "$(grep 'golangci-lint not found' "$tmp/out")"
printf 'module x\n\ngo 1.2.0\n\ntoolchain go9.9.9\n' >"$main/go.mod"
check "unavailable toolchain refuses without running any gofmt" "refused" "$(pre_commit)"
check "and says the commit is refused" \
    "❌ gofmt from the Go toolchain in go.mod could not be run or failed; commit refused." \
    "$(grep 'commit refused' "$tmp/out")"

[ "$failures" -eq 0 ] || exit 1
