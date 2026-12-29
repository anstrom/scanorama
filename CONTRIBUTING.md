# Contributing to Scanorama

Follow the [contributor and maintainer walkthrough](docs/PRODUCT_CONTRIBUTIONS.md) to review and submit
a scoped product draft. You can review the exported files without installing developer tools. Maintainers
refresh the catalog reference with `make product-docs` when accepting a new entry.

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

Other useful targets:

```bash
make dev-db-shell  # psql shell to the dev database
make dev-nuke      # tear down the dev DB and delete all data
make docs          # regenerate the OpenAPI spec and frontend API types
make help          # list every target
```

### Frontend

```bash
cd frontend
npm install
npm run dev      # dev server at http://localhost:5173 (proxies /api and /ws to :8080)
npm test         # Vitest unit tests
npm run build    # production build to frontend/dist/
```

### Docker (development and testing)

Docker is used for development and testing only. Scanorama itself runs on the host; the Compose
stacks in `docker/` provide supporting services:

| Stack | Service | Port | Notes |
|---|---|---|---|
| `docker-compose.dev.yml` | `postgres` | 5432 | Dev database `scanorama_dev`; matches `config/environments/config.dev.yaml` |
| `docker-compose.dev.yml` | `pgadmin` (profile `tools`) | 5050 | pgAdmin UI |
| `docker-compose.dev.yml` | `nginx-test`, `ssh-test` (profile `targets`) | 8081, 2222 | Scan targets, started with `make dev-targets` |
| `docker-compose.test.yml` | `postgres` | 5433 | Integration-test database on tmpfs; `make test` starts and stops it |

A host PostgreSQL already listening on 5432 (e.g. Homebrew) captures `localhost` connections and
causes `role "scanorama_dev" does not exist`.

Releases also publish `ghcr.io/anstrom/scanorama` images. They run `nmap` without raw-socket
access, so SYN and OS-detection scans do not work in them, and they are not a supported deployment
([#554](https://github.com/anstrom/scanorama/issues/554)).

## Project Structure

```
scanorama/
├── cmd/
│   ├── scanorama/          Entry point
│   └── cli/                Cobra commands (api, daemon, scan, discover, schedule, mcp, ...)
├── internal/
│   ├── api/                Server, route registration, handlers/, middleware/
│   ├── services/           Business logic between handlers and repositories
│   ├── db/                 Repositories, models, embedded SQL migrations, filter expressions
│   ├── scanning/           Scan queue and nmap execution
│   ├── discovery/          Host discovery and DNS sweep
│   ├── enrichment/         Banner grabbing, DNS, mDNS, SNMP, fingerprints
│   ├── devicetype/         Rule-based device type classifier
│   ├── mcpserver/          Stdio MCP server over the REST API
│   ├── scheduler/          Cron-driven scans and discovery
│   ├── profiles/           Scan profile management
│   ├── daemon/             Daemon lifecycle and privilege handling
│   ├── auth/, crypto/      API keys, OIDC/sessions, AES-GCM secrets
│   ├── frontend/           Serves the web UI embedded in the binary
│   └── config/, dns/, errors/, logging/, metrics/, nmapexec/, oui/
├── frontend/src/
│   ├── api/                Type-safe fetch client, generated types, TanStack Query hooks
│   ├── components/         Shared UI components
│   ├── lib/                Utilities (filter expressions, auth, WebSocket)
│   └── routes/             Page components, one file per route
├── config/environments/    Dev, example, and full-reference config files
├── deploy/                 systemd unit, install script, production config, package scripts
├── docker/                 Dev and test Docker Compose stacks
├── docs/                   CONFIGURATION.md, DEPLOYMENT.md, CLI.md, MCP.md, swagger/
└── test/                   End-to-end tests (skipped under -short) and their fixtures
```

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
  `git -c sequence.editor=true rebase -i --autosquash origin/main` before pushing (without `-i`,
  git before 2.44 leaves the fixups in place). Do not push `fixup!` commits or standalone
  "fix lint" commits.

Pull requests are merged with rebase, so every commit lands on `main` as written. Pull request
titles use the same format.

## Checks

The git hooks installed by `make setup-hooks` run these for you:

- **commit-msg**: the subject follows the commit format
- **pre-commit**: `gofmt -s`, `go vet`, `golangci-lint`
- **pre-push**: Go unit tests with the race detector, frontend lint, build and tests, swagger drift; each only
  when the push changes files it covers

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

For the 1.0 draft, freeze the pre-release SQL with the database owners after #2166.
Extend `retiredObjects` in `internal/db/baseline_integration_test.go`, then run
`scripts/generate-baseline.sh` twice with PostgreSQL 15 tools on PATH.
It replays `internal/db/*.sql` in a private cluster. Verify identical output and run
`TestBaselineFromHistory` against a disposable integration server with a matching
`pg_dump`. Record the final migration number and tested revision for #2167, then
remove the pre-release SQL files, the history migrator and the generator in the
last commit of that PR.

- After 1.0, leave `001_baseline.sql` and every shipped migration unchanged. Add the
  next file under `internal/db/migrations/`, starting with `002_description.sql`.
  Check `main` for the next number. Gaps and duplicates fail validation.
- Write forward-only SQL that runs inside one transaction. The runner records its
  checksum at commit. Test both an empty database and an upgrade from the previous
  release with existing rows, then verify a second start makes no changes.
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
