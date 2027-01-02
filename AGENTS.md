# Scanorama — Agent Rules

Rules for AI coding agents (Claude Code, Codex, …). `CLAUDE.md` imports this file; edit only `AGENTS.md`.

## Project State & Planning

**GitHub is the source of truth for current state and upcoming work.**

To determine the current version and what comes next:

```bash
git describe --tags --abbrev=0          # current released version
gh api repos/anstrom/scanorama/milestones \
  --jq '.[] | "\(.title) open=\(.open_issues) closed=\(.closed_issues)"'  # active milestones
gh issue list --state open --milestone "<title>"  # issues in a milestone
```

- There is no roadmap file in the repo — milestones and issues are the plan
- The next work items come from open issues on the active milestone
- When starting a new feature, check `gh issue view <NNN>` for the canonical spec

## Release

**Pushing a tag is the complete release action.** GoReleaser runs automatically via `.github/workflows/release.yml`.

```bash
git tag vX.Y.Z        # tag at HEAD of main
git push origin vX.Y.Z  # triggers CI → GoReleaser → GitHub release
```

Never use `gh release create`. Never write changelogs manually. The pipeline owns everything after the tag push.

## Commands and Approvals

These apply to every command you run or put in a brief, script or message, and to anything else that
needs the user's approval:

- **Explain first.** Before asking for approval, say what the action does, why you want it and what it
  changes. Approving a goal is not approving a command the user has not had explained.
- **Safe, quoted shell.** Commands must pass `shellcheck`: quote every variable and command
  substitution. Run anything beyond a simple command through `shellcheck` before running it.
- **Keep commands simple.** One visible effect per command: don't build a payload and send it in the
  same call.
- **Approval commands run alone.** A hook (`.claude/hooks/approval-scope.py`) refuses a script that contains
  a command from the `ask` list in `.claude/settings.json`, so that the approval prompt shows one short command.
- Pass these rules on in briefs to subagents and other threads: their approval prompts reach the user too.

## Architecture Rules

[docs/ARCHITECTURE_RULES.md](docs/ARCHITECTURE_RULES.md) is binding for all work on collection,
recognition, inventory and the views built on them:

- Read it before designing or writing such a change, and name it in briefs to subagents and other threads.
- Reviews check every change against it. A violation is a blocker, cited by rule number.
- Never bend or edit a rule to fit a change. Stop and ask the user; a rule changes only in its own PR.
- Its "Known exceptions" table covers existing code only. Remove an entry in the PR that closes its issue.

## Branch Workflow

Always branch off `main`. Never commit directly to `main` (branch protection enforced).

```bash
git checkout main && git pull --rebase origin main
git checkout -b feat/my-feature
```

### Worktrees and parallel sessions

Start every worktree or parallel session from the current `main`, not by resetting a stale one:

```bash
git fetch origin main:main      # bring the local main ref up to date first
git worktree add -b fix/my-fix ../wt-my-fix main
git merge --ff-only origin/main # catch a fresh branch up later, if main moved
```

Never use `git reset --hard` or `git clean` in a session brief, script or
worktree setup. They are on the `ask` list in `.claude/settings.json`, so every session that runs
one stops and waits for approval.

## Commits

### Format

```
<type>(<subsystem>): <description>
```

- **Scope** = subsystem name (`queue`, `handlers`, `smartscan`, `dashboard`) — never a plan/wave/ticket reference
- **Imperative mood**, present tense: "add X" not "added X"
- **`feat:` names the capability**, not the act of adding it: `feat(deploy): nfpm deb/rpm packaging`,
  not `feat(deploy): add nfpm deb/rpm packaging` (the "add" is implicit in `feat`)
- **No adjectives**, no marketing language: "implement pagination" not "add robust comprehensive pagination"
- **One concern per commit** — a PR has as many commits as it has distinct concerns; don't squash them into one

The `commit-msg` hook checks the format; it lets `fixup!`, merge and revert subjects through. The
scope may be left out only when no single subsystem fits. Types are listed in
[CONTRIBUTING.md](CONTRIBUTING.md#commits).

### Fixup commits — for correcting mistakes only

If you catch an error in a previous commit on the same branch (lint failure, typo, missed edge case), fix it with a fixup rather than a new standalone commit:

```bash
git commit --fixup=<sha>  # ties the correction to the original
git -c sequence.editor=true rebase -i --autosquash origin/main  # folds it in before pushing
```

Keep the `-i`: before git 2.44, `--autosquash` without it silently leaves the fixups in place.

Never push bare `fixup!` commits. Never add a standalone "fix lint" or "oops" commit — always tie it back to the original with `--fixup`.

### Force-pushing — `--force-with-lease` only

A branch already pushed needs a force-push after a rebase or autosquash. Always use
`--force-with-lease`, pinned to the remote commit you expect, so a push someone else made in the
meantime is refused instead of overwritten:

```bash
git fetch origin
git push --force-with-lease="my-branch:$(git rev-parse origin/my-branch)" origin HEAD:my-branch
```

Never use `-f`, `--force` or a `+branch` refspec, and never force-push `main`. The project settings
prompt on most of these forms, but not all (`git push origin my-branch -f` slips through), so the
rule is yours to keep.

## Before Every Push

The git hooks enforce quality automatically:
- **commit-msg**: checks the subject against the commit format
- **pre-commit**: runs `gofmt`, `go vet`, and `golangci-lint` on every commit
- **pre-push**: runs backend tests (`-short -race`), frontend lint, build and tests, and the swagger drift check,
  each only when the push changes files it covers compared to `origin/main` (the same areas as CI's path filters); a tag push runs all of them

`scripts/test-hooks.sh` tests the hooks; run it after changing one.

Before pushing, fold in fixup commits (see above) and run the fuller test suite:

```bash
go test -race ./internal/...   # fuller than the hook's -short run (~30s)
```

Run tests against the **committed** state, not the working tree. Unstaged changes can mask
failures CI will catch — ensure `git status` shows no unstaged modifications to source or
test files before running the suite.

If either test suite is red, fix before pushing — CI round-trip is 2–3 min.

## Pull Requests

- PR titles use the commit format too: `fix(schedules): keep disabled networks in schedule edits`, not
  `Correct disabled network selections`. The `PR Title` check enforces it and reruns when the title is edited.
  Retitle a PR made with GitHub's Revert button: `fix(schedules): revert ...`
- Always push the branch and open or update a PR for implementation work, unless the user asks to keep it local
- Every PR body must include `Closes #NNN` or `Fixes #NNN` (links to the issue and auto-closes it on merge)
- Use `Mentions #NNN` when the PR is related to but does not close the issue
- Merge strategy: always `gh pr merge --rebase --delete-branch` — never squash unless explicitly asked
- Delete the branch on merge, on GitHub and locally. Remove its worktree first: git refuses to delete a
  checked-out branch. If the merge left the local branch behind, run `git branch -d` before
  `git fetch --prune`: rebase merging leaves it unmerged into `main`, so `-d` accepts it only while its
  upstream `origin/<branch>` exists. If `-d` refuses, use `git branch -D` only when the PR is merged and the
  local tip is its head commit (`gh pr view <NNN> --json headRefOid`)
- Update the PR title and body with `gh pr edit` after any significant change to the branch
- Run `/review-pr` on every implementation — see **Code Review**

### Test plans

Test plans are for **live/manual verification only** — things CI cannot check.

Never list `go test`, lint, build steps, or swagger checks as manual checkboxes. If behavior can be tested automatically, write the test — a checkbox is not a substitute.

## Linting

The pre-commit hook blocks commits with lint failures. To fix before committing:

```bash
make lint-fix   # auto-fixes formatting, imports, and simple issues
make lint       # shows what still needs manual attention
```

The rules are in `.golangci.yml`. The SQL rule allows direct database calls
in tests and keeps production calls in `internal/db` and the API key and
session repositories in `internal/auth`.

## Swagger

Run `make docs` after any handler, route, or type change. Swagger drift is a CI blocker.

```bash
make docs
./scripts/docs-drift.sh  # must report nothing
```

This also runs Orval (`frontend/orval.config.ts`), which writes the typed functions and types in
`frontend/src/api/generated.ts`. They send every request through `request()` in `api/client.ts`, the one
place for the base URL, sign-in handling, query strings and answers. The functions return
`{ data, error, response }` and reject only without a usable answer.

The pre-push hook catches this locally. A CI failure here means the hook was skipped.

## Testing

Tests are not optional. Every PR that adds or changes behavior must include tests. "We'll add tests later" is not accepted.

### Backend (Go)

**Handlers** — test via `httptest` + `gorilla/mux`, never call the real service. Use a local mock struct with function fields so each test case wires only what it needs.

Every new handler needs tests for: **200 success**, **400 bad input**, **404/500 error path**.

Assert on JSON key names using `map[string]any` (not the Go struct) to catch missing `json:"..."` tags:
```go
var raw map[string]any
require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
assert.Equal(t, "expected", raw["snake_case_key"])
```

**Services** — use `go-sqlmock` for DB-touching code. Set up expectations with `mock.ExpectQuery(...).WillReturnRows(...)` and assert `mock.ExpectationsWereMet()` at the end. Use interface mocks (not real dependencies) for everything else.

**Nil vs empty slice** — when a method returns a slice that will be JSON-encoded, always return `make([]T, 0)` not `nil`. Test that the wire format is `[]` not `null`:
```go
assert.Equal(t, "[]\n", w.Body.String())
```

**nmap** — tests never run the real nmap: in a test binary `nmapexec` returns `ErrDisabledInTests` instead. Stub it with `nmapexec.SetForTest(t, runner)`, or `nmapexec.BinaryRunner(path)` for a fake nmap script (not in parallel tests). Tests that need the real nmap skip unless `SCANORAMA_TEST_REAL_NMAP=1`, which only CI's integration job sets, for `test/` and `internal/scanning`; `make test` skips them. Never set it for unit runs — a real nmap scans the network.

### Frontend (TypeScript)

**Hooks** — test via `renderHookWithQuery` from `test/utils`. Hooks call the generated functions; tests keep those real and replace `client.ts` below them with `test/api`, which has one stub per HTTP method. A stub gets the filled-in path and, if there are any, `{ params, body, cache, headers, signal }`. Build responses with small `ok()` and `fail()` helpers:

```ts
vi.mock("../client", () => import("../../test/api"))
import { api } from "../../test/api"

api.GET.mockReturnValue(ok({ id: "h1" }))
expect(api.GET).toHaveBeenCalledWith("/hosts/h1", { cache: "no-store" })
```

Cover: loading state, success with real data assertions, error state.

**Page components** — test via `renderWithRouter`. Mock every hook the component uses with `vi.mock(...)` at the top of the file, and set defaults in `setupDefaultMocks()` called from `beforeEach`. Every hook in the component = one `vi.mock` in the test file, or CI fails with "No QueryClient set".

**What to assert** — check rendered text, not component internals. Test loading skeletons (`animate-pulse`), empty states, and error states in addition to the happy path.

### What counts as coverage

- Happy path: required
- Primary error path (service error, DB error, not found): required
- Bad input / validation (400): required for handlers
- Edge cases that appear in the PR (nil manager, empty result, zero count): required if the code handles them

Tautological tests that only assert Go/TS language invariants (e.g. `assert.Equal(t, "idle", "idle")`) do not count.

## Code Review

Every implementation gets one `/review-pr` run before it is reported done. When you open a PR, a
project hook queues the review right after `gh pr create` — don't also run it beforehand. When the
work doesn't end in a PR, run `/review-pr --branch` yourself. The skill
(`.claude/skills/review-pr/SKILL.md`) owns the review prompts and checklists.

## Go Code Conventions

- Wrap errors with `fmt.Errorf("context: %w", err)` for stack-traceable error chains
- Use `sql.ErrNoRows` specifically for not-found; wrap in `apierrors.NewScanError(apierrors.CodeNotFound, ...)`
- Repository pattern: all DB access via `*Repository` structs in `internal/db` (API keys and UI sessions: `internal/auth/*_repository.go`), never raw queries in handlers or services

## Project Structure

The layout is in [CONTRIBUTING.md](CONTRIBUTING.md#project-structure). What it doesn't make obvious:

- Never edit `docs/swagger/` or `frontend/src/api/generated.ts` by hand; `make docs` generates them.
- `docs/swagger_docs.go` holds general API info only; endpoints are annotated on their handlers in `internal/api`.
- Database tests in `internal/` use the build tag `integration`; `test/` is skipped under `-short`.

## Local Development

`make help` lists every target. `make ci` is a read-only mirror of CI; `make test` also runs the integration
tests, on a test DB it starts on **port 5433**.

- The dev DB (Docker) listens on **5432**, matching `config/environments/config.dev.yaml` (`scanorama_dev`). A host Postgres on
  5432 (e.g. Homebrew) captures `localhost` connections and causes `role "scanorama_dev" does not exist`.
- `make dev` runs the backend **as root via sudo** and needs Docker running and an interactive sudo prompt —
  ask before starting it.
- Never run `make dev-nuke` without asking; it deletes the dev volumes.

## Gotchas

- **Go version lives in `go.mod`'s `toolchain` line.** The `go` directive is the language floor and
  must stay *below* `toolchain` — `go mod tidy` (which Renovate runs) deletes a `toolchain` line at or
  below the `go` directive, silently stopping Go toolchain updates. Stdlib CVEs are fixed by bumping
  `toolchain`, not by any dependency PR.
- **Deployment target is bare-metal Linux**: static binary + systemd + local PostgreSQL. scanorama
  execs the system `nmap`; raw-socket capabilities go on the **nmap binary**, not scanorama. Prefer
  systemd `User=`/`Group=` for privilege drop until #554 lands.
