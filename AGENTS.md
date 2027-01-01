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
- **One concern per commit** — if a commit touches two unrelated things, split it

The `commit-msg` hook checks the format; it lets `fixup!`, merge and revert subjects through. The
scope may be left out only when no single subsystem fits.

### Types

`feat` · `fix` · `docs` · `refactor` · `test` · `chore` · `ci` · `perf`

### One commit per logical concern

A PR should have as many commits as it has distinct concerns. Examples of correct granularity:

```
feat(db): add scan_results table migration
feat(api): add GET /scan-results endpoint
feat(dashboard): add scan results widget
ci: add nightly scan job
```

Do **not** squash these into one. Keep them discrete so the history is readable per subsystem.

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

Before pushing, squash fixup commits and verify the fuller test suite passes:

```bash
git -c sequence.editor=true rebase -i --autosquash origin/main
go test -race ./internal/...   # fuller than the hook's -short run (~30s)
git push origin my-branch      # hook runs lint + swagger + tests; force-with-lease if already pushed
```

Run tests against the **committed** state, not the working tree. Unstaged changes can mask
failures CI will catch — ensure `git status` shows no unstaged modifications to source or
test files before running the suite.

If either test suite is red, fix before pushing — CI round-trip is 2–3 min.

## Pull Requests

- PR titles use the commit format too: `fix(schedules): keep disabled networks in schedule edits`, not
  `Correct disabled network selections`. The `PR Title` check enforces it and reruns when the title is edited.
  Retitle a PR made with GitHub's Revert button: `fix(schedules): revert ...`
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

Key rules enforced by `.golangci.yml`:

| Rule | Constraint |
|------|-----------|
| `lll` | Lines ≤ 120 characters |
| `mnd` | No magic numbers in arguments, return values, conditions, cases, or operations |
| `nestif` | Extract deeply nested if-else blocks to helper functions |
| `goconst` | Strings appearing 3+ times must be named constants |
| `funlen` | Functions ≤ 100 lines and ≤ 50 statements |
| `gocyclo` | Cyclomatic complexity ≤ 15 |
| `forbidigo` | No SQL calls (`QueryContext`, `ExecContext`, `GetContext`, ...) outside `internal/db` and the two auth repositories (`internal/auth/{apikey,session}_repository.go`); the allowlist of older files in `.golangci.yml` only shrinks |

Fix lint violations with `git commit --fixup` + autosquash — never standalone fix commits.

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

**Handlers** — test via `httptest` + `gorilla/mux`, never call the real service. Use a local mock struct with function fields so each test case wires only what it needs:

```go
type mockMyServicer struct {
    doThingFn func(ctx context.Context, id uuid.UUID) (*MyResult, error)
}
func (m *mockMyServicer) DoThing(ctx context.Context, id uuid.UUID) (*MyResult, error) {
    return m.doThingFn(ctx, id)
}
```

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

**Hooks** — test via `renderHookWithQuery` from `test/utils`. Hooks call the generated functions; tests keep those real and replace `client.ts` below them with `test/api`, which has one stub per HTTP method. A stub gets the filled-in path and, if there are any, `{ params, body, cache, headers, signal }`. Provide `ok()` and `fail()` helpers for clean response construction:

```ts
vi.mock("../client", () => import("../../test/api"))
import { api } from "../../test/api"

const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() })
const fail = (msg = "error") => Promise.resolve({ data: undefined, error: { message: msg }, response: new Response() })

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

- Return `make([]T, 0)` (not `var s []T`) when a nil slice would serialize as JSON `null` — prefer `[]` at API boundaries
- Wrap errors with `fmt.Errorf("context: %w", err)` for stack-traceable error chains
- Use `sql.ErrNoRows` specifically for not-found; wrap in `apierrors.NewScanError(apierrors.CodeNotFound, ...)`
- Repository pattern: all DB access via `*Repository` structs in `internal/db` (API keys and UI sessions: `internal/auth/*_repository.go`), never raw queries in handlers or services

## Project Structure

```
cmd/
  scanorama/      — main binary
  cli/            — cobra commands (server, daemon, setup, scan, ...)
internal/
  api/            — routes.go (route registration), handlers/, middleware/
  services/       — business logic
  db/             — repositories + migrations (internal/db/migrations/*.sql, embedded via go:embed)
  scanning/       — scan queue, nmap execution
  discovery/      — host discovery, DNS sweep
  enrichment/     — banner grabbing, DNS, mDNS, SNMP, fingerprints
  scheduler/      — cron-driven scans and discovery
  profiles/       — scan profile management
  daemon/         — daemon lifecycle, privilege handling
  auth/ crypto/   — API keys, AES-GCM secrets
  frontend/       — embedded web UI handler; `make ui` fills dist/ (gitignored)
  config/ dns/ errors/ logging/ metrics/
frontend/src/
  api/hooks/      — React Query hooks
  api/generated.ts — functions and types generated from swagger by Orval (never edit manually)
  api/client.ts   — request(): the one place that fetches for them
  routes/         — page components
  components/     — shared UI
docs/
  swagger/        — generated (never edit manually)
  swagger_docs.go — general API info only; endpoints are annotated on their handlers in internal/api
test/             — end-to-end tests (skipped under -short); DB tests in internal/ use build tag `integration`
```

## Local Development

| Command | What it does |
|---------|--------------|
| `make dev` | Starts the dev DB (Docker), rebuilds, runs backend **as root via sudo** (nmap SYN/OS scans) + Vite frontend in the background |
| `make stop` / `make dev-down` | Stop backend+frontend / stop dev containers |
| `make dist` / `sudo make install` | Binary with embedded UI / install it as the systemd service (deploy/install.sh) |
| `make test-unit` | Go unit tests, no DB |
| `make test` | All Go tests incl. `-tags=integration`; starts the test DB on **port 5433** |
| `make ci` | Local mirror of CI (fmt, vet, lint, tidy, tests, frontend, swagger drift); regenerates swagger + `generated.ts` |
| `npm --prefix frontend test` / `run lint` / `run build` | Frontend tests (vitest), eslint, type-check + build |

- The dev DB (Docker) listens on **5432**, matching `config/environments/config.dev.yaml` (`scanorama_dev`). A host Postgres on
  5432 (e.g. Homebrew) captures `localhost` connections and causes `role "scanorama_dev" does not exist`.
- `make dev` needs Docker running and an interactive sudo prompt — ask before starting it.
- Never run `make dev-nuke` without asking; it deletes the dev volumes.

## Gotchas

- **Go version lives in `go.mod`'s `toolchain` line.** The `go` directive is the language floor and
  must stay *below* `toolchain` — `go mod tidy` (which Renovate runs) deletes a `toolchain` line at or
  below the `go` directive, silently stopping Go toolchain updates. Stdlib CVEs are fixed by bumping
  `toolchain`, not by any dependency PR.
- **Deployment target is bare-metal Linux**: static binary + systemd + local PostgreSQL. scanorama
  execs the system `nmap`; raw-socket capabilities go on the **nmap binary**, not scanorama. Prefer
  systemd `User=`/`Group=` for privilege drop until #554 lands. Tracking issue: #860.
