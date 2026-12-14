# Contributing to Scanorama

## Prerequisites

- Go (the version in `go.mod`'s `toolchain` line)
- Node.js (the version in `.nvmrc`)
- Docker, for the development and test databases
- nmap 7.0+
- golangci-lint (`make dev-setup` installs the version CI uses)

## Setup

```bash
make dev-setup   # Go modules, npm dependencies, golangci-lint, git hooks
make dev         # dev database, backend (as root, for nmap SYN scans) and Vite frontend
```

`make help` lists every target.

## Workflow

1. Open or pick a GitHub issue. Milestones and issues are the plan; there is no roadmap file.
2. Branch off `main`. Direct commits to `main` are blocked.
3. Make the change, with tests.
4. Run `make ci` and, for database changes, `make test`.
5. Open a pull request whose body includes `Closes #NNN` or `Fixes #NNN`.

## Commits

```
<type>(<subsystem>): <description>
```

- **Types**: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `ci`, `perf`.
- **Scope** is the subsystem (`handlers`, `db`, `scanning`, `dashboard`, ...), never a ticket or plan reference.
- Imperative mood, no adjectives: `implement pagination`, not `add robust pagination`.
- A `feat` subject names the capability: `feat(deploy): nfpm deb/rpm packaging`.
- One concern per commit. A pull request has as many commits as it has distinct concerns.
- Correct a mistake in an earlier commit on the branch with `git commit --fixup=<sha>` and
  `git rebase --autosquash origin/main` before pushing. Do not push `fixup!` commits or
  standalone "fix lint" commits.

Pull requests are merged with rebase, so every commit lands on `main` as written.

## Checks

The git hooks installed by `make setup-hooks` run these for you:

- **pre-commit**: `gofmt -s`, `go vet`, `golangci-lint`
- **pre-push**: Go unit tests with the race detector, frontend lint, build and tests, swagger drift

| Command | What it does |
|---|---|
| `make ci` | Local mirror of CI: format, vet, lint, module tidiness, unit tests, frontend, swagger drift |
| `make test-unit` | Go unit tests, no database |
| `make test` | All Go tests including integration; starts the test database on port 5433 |
| `make lint` / `make lint-fix` | Run golangci-lint / apply its automatic fixes |
| `npm --prefix frontend test` | Frontend tests (vitest) |

The lint configuration is in `.golangci.yml`. The limits that most often need attention are line
length (120), function length (100 lines, 50 statements), cyclomatic complexity (15) and magic
numbers.

## Tests

Every change in behavior comes with tests.

- **Handlers**: `httptest` with `gorilla/mux` and a mock of the service interface. Cover success,
  bad input (400) and the primary error path. Decode responses into `map[string]any` so missing
  `json` tags are caught.
- **Services and repositories**: `go-sqlmock` for unit tests; tests that need a real database
  carry the `integration` build tag and run under `make test`.
- **Frontend hooks**: `renderHookWithQuery` with the `api` module mocked; cover loading, success
  and error states.
- **Frontend pages**: `renderWithRouter` with every hook the page uses mocked.
- **End-to-end**: `test/` holds tests against a running database; they are skipped under `-short`.

Name test files after the behavior they cover, not after a coverage target.

## API changes

Swagger annotations are the source of the OpenAPI spec and of `frontend/src/api/types.ts`. After
changing a handler, route or request/response type:

```bash
make docs
```

Commit the regenerated files under `docs/swagger/` and `frontend/src/api/types.ts`. Never edit
them by hand; CI fails on drift.

Methods that return a slice for JSON encoding return `make([]T, 0)`, never `nil`, so the wire
format is `[]` and not `null`.

## Database changes

- Add a migration as the next numbered file in `internal/db/` (`NNN_description.sql`). Each number
  is used once; check `main` for the current highest number before opening the pull request.
- Migrations are forward-only and run automatically on startup. Write them to be re-runnable
  (`IF NOT EXISTS`, `ON CONFLICT DO NOTHING`).
- A `NOT NULL` column added to an existing table needs a default or a backfill.
- All database access goes through the repositories in `internal/db`.

## Pull requests

- The body links its issue with `Closes #NNN`, `Fixes #NNN` or `Mentions #NNN`.
- A test plan lists only what CI cannot check. Anything that can be automated gets a test instead.
- Update the title and body when the branch changes significantly.

## Releases

Pushing a `vX.Y.Z` tag at the head of `main` is the whole release: CI runs, then GoReleaser
builds the artifacts and writes the changelog.

## Security

Report vulnerabilities privately to the maintainers, not in a public issue.

## License

Contributions are licensed under the project's [MIT license](LICENSE).
