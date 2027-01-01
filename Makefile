# Scanorama Makefile
# Run `make` or `make help` to see available targets.

# ─── Configuration ───────────────────────────────────────────────────────────

BINARY_NAME  ?= scanorama
BUILD_DIR    := build
COVERAGE_FILE := coverage.out
PID_FILE         := .backend.pid
FRONTEND_PID_FILE := .frontend.pid

# Version from git: the tag on a release commit (v0.28.0); otherwise the last
# tag, the commits since it and the commit (v0.28.0-47-gb1b8194), plus -dirty
# for uncommitted changes, so an untagged build isn't taken for the release.
GIT_VERSION := $(shell git describe --tags --always --dirty --match 'v[0-9]*' 2>/dev/null)
VERSION     ?= $(if $(GIT_VERSION),$(GIT_VERSION),dev)
COMMIT      := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_TIME  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS     := -X 'main.version=$(VERSION)' -X 'main.commit=$(COMMIT)' -X 'main.buildTime=$(BUILD_TIME)'

# Go
GO      := go
GOTEST  := $(GO) test -race
GOBUILD := $(GO) build

# Packages to test and vet. `./...` also matches Go sources that some npm
# packages ship under frontend/node_modules, which CI (no node_modules) never sees.
GO_PKGS = $(shell $(GO) list $(GO_TAGS) ./... | grep -v /frontend/node_modules/)

# golangci-lint version pinned in CI (Renovate bumps it there); `dev-setup` installs the same one
GOLANGCI_LINT_VERSION := $(shell sed -n '/golangci-lint-action/,/version:/s/^ *version: *\(v[0-9.]*\).*/\1/p' \
	.github/workflows/main.yml)
GOLANGCI_LINT_INSTALL := curl -sSfL \
	https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh \
	| sh -s -- -b $$(go env GOPATH)/bin $(GOLANGCI_LINT_VERSION)

# Docker compose
DOCKER_COMPOSE  := docker compose
DEV_COMPOSE     := docker/docker-compose.dev.yml
TEST_COMPOSE    := docker/docker-compose.test.yml

# Dev config — copied to root on first `make run`
DEV_CONFIG_SRC  := config/environments/config.dev.yaml
DEV_CONFIG      := config.yaml

# API server defaults (can override: make run PORT=9090)
HOST ?= 127.0.0.1
PORT ?= 8080

# Test database (used by `make test` — on port 5433 to avoid clashing with dev DB)
export TEST_DB_HOST     := localhost
export TEST_DB_PORT     := 5433
export TEST_DB_NAME     := scanorama_test
export TEST_DB_USER     := test_user
export TEST_DB_PASSWORD := test_password

# ─── Default ─────────────────────────────────────────────────────────────────

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@printf '\n\033[1mScanorama\033[0m — $(VERSION)\n\n'
	@printf '\033[1mQuick start:\033[0m\n'
	@printf '  make dev           Ensure DB is up; rebuild + restart backend + frontend in the background\n'
	@printf '  make stop          Stop background backend and frontend\n'
	@printf '  make test          Run all tests\n'
	@printf '  make build         Build the binary\n'
	@printf '  make dist          Build the binary with the web UI embedded\n'
	@printf '  sudo make install  Install it as a systemd service (after make dist)\n'
	@printf '\n'
	@printf '\033[1mAll targets:\033[0m\n'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@printf '\n'

# ─── Build ───────────────────────────────────────────────────────────────────

.PHONY: build
build: ## Build the scanorama binary
	@echo "Building $(BINARY_NAME) $(VERSION)..."
	@mkdir -p $(BUILD_DIR)
	@$(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/scanorama
	@echo "✓ $(BUILD_DIR)/$(BINARY_NAME)"

# The web UI is embedded into the binary from internal/frontend/dist. `build`
# alone embeds whatever is there (only a placeholder on a fresh clone); `dist`
# rebuilds the UI first and is what a deployment should use.
UI_EMBED_DIR := internal/frontend/dist

.PHONY: ui
ui: ## Build the web UI into internal/frontend/dist for embedding
	@echo "Building web UI..."
	@npm ci --prefix frontend --no-audit --no-fund --loglevel=error
	@npm run build --prefix frontend
	@find $(UI_EMBED_DIR) -mindepth 1 ! -name .keep -delete
	@cp -R frontend/dist/. $(UI_EMBED_DIR)/
	@echo "✓ $(UI_EMBED_DIR)"

.PHONY: dist
dist: ## Build the binary with the web UI embedded (what `make install` installs)
	@# Sequential on purpose: under make -j, build could embed a half-copied UI.
	@$(MAKE) --no-print-directory ui
	@$(MAKE) --no-print-directory build

.PHONY: install
install: ## Install build/scanorama as a systemd service: run `make dist`, then `sudo make install`
	@test "$$(id -u)" -eq 0 || (echo "✗ install needs root: sudo make install" && exit 1)
	@test -x $(BUILD_DIR)/$(BINARY_NAME) \
		|| (echo "✗ $(BUILD_DIR)/$(BINARY_NAME) missing: run 'make dist' as your user first" && exit 1)
	@./deploy/install.sh $(BUILD_DIR)/$(BINARY_NAME)

.PHONY: clean
clean: ## Remove build artifacts and coverage files
	@rm -rf $(BUILD_DIR)
	@rm -f $(COVERAGE_FILE) $(COVERAGE_FILE).html
	@find . -name "*.test" -type f -delete
	@find . -name "coverage.txt" -type f -delete
	@rm -f ./*.out
	@echo "✓ Clean"

# ─── Run ─────────────────────────────────────────────────────────────────────

.PHONY: stop
stop: ## Stop background backend and frontend (started by 'make dev')
	@if [ -f $(PID_FILE) ]; then \
		PID=$$(cat $(PID_FILE)); \
		if sudo kill -0 "$$PID" 2>/dev/null; then \
			sudo kill "$$PID" && echo "✓ Backend stopped  (pid $$PID)"; \
		else \
			echo "  Backend pid $$PID is not running"; \
		fi; \
		rm -f $(PID_FILE); \
	else \
		echo "  No backend PID file found"; \
	fi
	@if [ -f $(FRONTEND_PID_FILE) ]; then \
		PID=$$(cat $(FRONTEND_PID_FILE)); \
		if kill -0 "$$PID" 2>/dev/null; then \
			kill "$$PID" && echo "✓ Frontend stopped (pid $$PID)"; \
		else \
			echo "  Frontend pid $$PID is not running"; \
		fi; \
		rm -f $(FRONTEND_PID_FILE); \
	else \
		echo "  No frontend PID file found"; \
	fi



.PHONY: nmap-check
nmap-check: ## Check whether nmap has the SUID bit set; set it if missing (requires sudo)
	@NMAP_BIN=$$(readlink -f $$(which nmap) 2>/dev/null || which nmap 2>/dev/null); \
	if [ -z "$$NMAP_BIN" ]; then \
		echo "✗ nmap not found in PATH — install it first (brew install nmap)"; \
		exit 1; \
	fi; \
	if [ -u "$$NMAP_BIN" ]; then \
		echo "✓ nmap SUID OK ($$NMAP_BIN)"; \
	else \
		echo "⚠ nmap at $$NMAP_BIN does not have the SUID bit set."; \
		echo "  SYN scans and OS detection require nmap to run as root."; \
		echo "  Setting SUID now (you may be prompted for your password)..."; \
		sudo chmod u+s "$$NMAP_BIN" && echo "✓ SUID set on $$NMAP_BIN" || \
			echo "  Could not set SUID — SYN/OS-detection scans will fail until it is set."; \
	fi

.PHONY: dev
dev: build dev-db-up dev-config frontend-deps ## Ensure DB is up; rebuild + restart backend + frontend in the background
	@# ── backend ────────────────────────────────────────────────────────────
	@if [ -f $(PID_FILE) ]; then \
		PID=$$(cat $(PID_FILE)); \
		if sudo kill -0 "$$PID" 2>/dev/null; then \
			sudo kill "$$PID" && echo "↺ Stopped existing backend (pid $$PID)"; \
			sleep 0.3; \
		fi; \
		rm -f $(PID_FILE); \
	fi
	@# If sudo requires a password, prompt now (foreground) before backgrounding.
	@sudo -n true 2>/dev/null || sudo -v
	@# Run as root so nmap can perform SYN scans and OS detection without SUID.
	@# Privileges are dropped to daemon.user after initialisation if configured.
	@# Share one persistent development key across restarts and worktrees.
	@set -e; \
	if [ -z "$${SCANORAMA_SECRET_KEY+x}" ]; then \
		key_dir="$${XDG_CONFIG_HOME:-$$HOME/.config}/scanorama"; \
		mkdir -p "$$key_dir"; \
		sh deploy/ensure-secret-key.sh "$$key_dir/dev.env"; \
		SCANORAMA_SECRET_KEY="$$(sed -En \
			's/^[[:space:]]*(export[[:space:]]+)?SCANORAMA_SECRET_KEY[[:space:]]*=[[:space:]]*([[:xdigit:]]{64})[[:space:]]*$$/\2/p' \
			"$$key_dir/dev.env")"; \
		if [ "$${#SCANORAMA_SECRET_KEY}" -ne 64 ]; then \
			echo "Expected one SCANORAMA_SECRET_KEY with 64 hex characters in $$key_dir/dev.env" >&2; exit 1; \
		fi; \
		export SCANORAMA_SECRET_KEY; \
	fi; \
	sudo -E $(BUILD_DIR)/$(BINARY_NAME) api \
		--config $(DEV_CONFIG) \
		--host $(HOST) \
		--port $(PORT) \
		--verbose \
		> /tmp/scanorama-backend.log 2>&1 & \
	echo $$! > $(PID_FILE)
	@echo "✓ Backend  (pid $$(cat $(PID_FILE))) — http://$(HOST):$(PORT)/api/v1/health"
	@echo "  logs: tail -f /tmp/scanorama-backend.log"
	@# ── frontend ───────────────────────────────────────────────────────────
	@if [ -f $(FRONTEND_PID_FILE) ]; then \
		PID=$$(cat $(FRONTEND_PID_FILE)); \
		if kill -0 "$$PID" 2>/dev/null; then \
			kill "$$PID" && echo "↺ Stopped existing frontend (pid $$PID)"; \
			sleep 0.3; \
		fi; \
		rm -f $(FRONTEND_PID_FILE); \
	fi
	@cd frontend && npx vite --clearScreen false \
		> /tmp/scanorama-frontend.log 2>&1 & \
	FPID=$$!; \
	echo $$FPID > ../$(FRONTEND_PID_FILE); \
	echo "✓ Frontend (pid $$FPID) — http://localhost:5173"; \
	echo "  logs: tail -f /tmp/scanorama-frontend.log"



.PHONY: frontend-deps
frontend-deps:
	@cd frontend && npm install --silent

.PHONY: dev-config
dev-config:
	@if [ ! -f $(DEV_CONFIG) ]; then \
		cp $(DEV_CONFIG_SRC) $(DEV_CONFIG); \
		chmod 600 $(DEV_CONFIG); \
		echo "✓ Created $(DEV_CONFIG) from $(DEV_CONFIG_SRC)"; \
	fi

# ─── Dev Infrastructure ─────────────────────────────────────────────────────

.PHONY: dev-db-up
dev-db-up: ## Start dev PostgreSQL (port 5432)
	@echo "Starting dev database..."
	@$(DOCKER_COMPOSE) -f $(DEV_COMPOSE) up -d --wait postgres
	@echo "✓ Dev database ready (localhost:5432)"

.PHONY: dev-down
dev-down: ## Stop dev infrastructure
	@echo "Stopping dev stack..."
	@$(DOCKER_COMPOSE) -f $(DEV_COMPOSE) --profile tools --profile targets down
	@echo "✓ Dev stack stopped"

.PHONY: dev-nuke
dev-nuke: ## Stop dev infrastructure and delete all data
	@echo "Destroying dev stack and volumes..."
	@$(DOCKER_COMPOSE) -f $(DEV_COMPOSE) --profile tools --profile targets down -v
	@echo "✓ Dev stack destroyed"

.PHONY: dev-db-shell
dev-db-shell: ## Open psql shell to dev database
	@$(DOCKER_COMPOSE) -f $(DEV_COMPOSE) exec postgres psql -U scanorama_dev -d scanorama_dev



.PHONY: dev-targets
dev-targets: ## Start scan test targets (nginx + SSH)
	@$(DOCKER_COMPOSE) -f $(DEV_COMPOSE) --profile targets up -d
	@echo "✓ Test targets: nginx (8081), SSH (2222)"

# ─── Test Database ───────────────────────────────────────────────────────────
# Test DB runs on port 5433 so it never conflicts with the dev DB on 5432.

.PHONY: test-db-up
test-db-up: ## Start test database (port 5433)
	@echo "Starting test database..."
	@TEST_DB_PORT=$(TEST_DB_PORT) $(DOCKER_COMPOSE) -f $(TEST_COMPOSE) up -d --wait
	@echo "✓ Test database ready (localhost:$(TEST_DB_PORT))"

.PHONY: test-db-down
test-db-down: ## Stop test database
	@$(DOCKER_COMPOSE) -f $(TEST_COMPOSE) down -v 2>/dev/null || true
	@echo "✓ Test database stopped"



.PHONY: test-db-shell
test-db-shell: ## Open psql shell to test database
	@$(DOCKER_COMPOSE) -f $(TEST_COMPOSE) exec postgres psql -U $(TEST_DB_USER) -d $(TEST_DB_NAME)

# ─── Testing ─────────────────────────────────────────────────────────────────

.PHONY: test-unit
test-unit: ## Run unit tests (no database needed)
	@echo "Running unit tests..."
	@$(GOTEST) -short $(GO_PKGS)
	@echo "✓ Unit tests passed"

# Use the test server's own pg_dump for migration comparisons.
test coverage: export TEST_DB_COMPOSE := $(abspath $(TEST_COMPOSE))

.PHONY: test
test: test-db-up ## Run all tests (starts test DB automatically)
	@echo "Running all tests..."
	@$(GOTEST) -v -count=1 -tags=integration $(GO_PKGS) || ($(MAKE) test-db-down; exit 1)
	@echo "✓ All tests passed"
	@$(MAKE) test-db-down



.PHONY: coverage
coverage: test-db-up ## Generate coverage report
	@echo "Running tests with coverage..."
	@$(GOTEST) -tags=integration -coverprofile=$(COVERAGE_FILE) -covermode=atomic $(GO_PKGS) \
		|| ($(MAKE) test-db-down; exit 1)
	@$(MAKE) test-db-down
	@$(GO) tool cover -html=$(COVERAGE_FILE) -o $(COVERAGE_FILE).html
	@echo ""
	@$(GO) tool cover -func=$(COVERAGE_FILE) | tail -1
	@echo "✓ Report: $(COVERAGE_FILE).html"

.PHONY: coverage-diff
coverage-diff: coverage ## Show per-file coverage for Go files changed vs main (mirrors Codecov patch check)
	@echo ""
	@echo "Coverage for files changed vs main:"
	@BASE=$$(git merge-base origin/main HEAD 2>/dev/null || echo "origin/main"); \
	git diff --name-only $$BASE HEAD -- '*.go' \
		| grep -v '_test\.go' | grep -v '/mocks/' \
		| while read f; do \
			$(GO) tool cover -func=$(COVERAGE_FILE) 2>/dev/null \
				| grep "$$f" | tail -1; \
		done | grep -v '^$$' || echo "  (no data — run make coverage first)"
	@echo ""
	@echo "Total project coverage:"
	@$(GO) tool cover -func=$(COVERAGE_FILE) 2>/dev/null | tail -1 || echo "  (no data — run make coverage first)"
	@echo ""
	@echo "Codecov thresholds (.codecov.yml):"
	@echo "  patch:   >=40% of new/changed lines covered (informational only)"
	@echo "  project: must not drop >2% from base branch (blocking)"
	@echo ""
	@echo "Tip: open coverage.out.html for a line-by-line view — red = uncovered."



# ─── Code Quality ────────────────────────────────────────────────────────────

.PHONY: fmt
fmt: ## Format Go code
	@./scripts/gofmt.sh -s -w .
	@echo "✓ Formatted"

.PHONY: vet
vet: GO_TAGS := -tags=integration
vet: ## Run go vet including integration tests
	@$(GO) vet $(GO_TAGS) $(GO_PKGS)
	@echo "✓ Vet passed"

.PHONY: lint
lint: ## Run golangci-lint
	@./scripts/golangci-lint.sh run ./...
	@echo "✓ Lint passed"

# Semgrep registry rule sets. Their license (semgrep.dev/legal/rules-license)
# allows internal use but not redistribution, so they are downloaded into a
# gitignored directory, never committed.
SEMGREP_RULESETS := golang security-audit
SEMGREP_RULES_DIR := .semgrep-rules

.PHONY: semgrep
semgrep: ## Run semgrep with the registry Go and security-audit rules (what CI runs)
	@command -v semgrep >/dev/null 2>&1 \
		|| (echo "Install: https://semgrep.dev/docs/getting-started/" && exit 1)
	@[ -d $(SEMGREP_RULES_DIR) ] || $(MAKE) --no-print-directory semgrep-rules
	@semgrep scan --config $(SEMGREP_RULES_DIR) --metrics=off --error

.PHONY: semgrep-rules
semgrep-rules: ## Download the semgrep rule sets into .semgrep-rules (gitignored)
	@mkdir -p $(SEMGREP_RULES_DIR)
	@for r in $(SEMGREP_RULESETS); do \
		curl -sfSL --retry 5 --retry-all-errors -o $(SEMGREP_RULES_DIR)/$$r.yaml.tmp \
			"https://semgrep.dev/c/p/$$r" || exit 1; \
		mv $(SEMGREP_RULES_DIR)/$$r.yaml.tmp $(SEMGREP_RULES_DIR)/$$r.yaml; \
		echo "✓ p/$$r -> $(SEMGREP_RULES_DIR)/$$r.yaml"; \
	done

.PHONY: lint-fix
lint-fix: ## Auto-fix formatting, imports and simple lint issues (rewrites files)
	@./scripts/gofmt.sh -s -w .
	@./scripts/golangci-lint.sh run --fix ./...
	@echo "✓ Lint fixes applied"

.PHONY: check
check: fmt vet test-unit ## Quick checks: format, vet, unit tests

# ─── Dependencies ────────────────────────────────────────────────────────────

.PHONY: deps
deps: ## Download and tidy Go dependencies
	@$(GO) mod download
	@$(GO) mod tidy
	@echo "✓ Dependencies ready"



# ─── OUI data ────────────────────────────────────────────────────────────────

# Directory holding the IEEE registry CSVs (oui.csv, mam.csv, oui36.csv, iab.csv),
# e.g. the usr/share/ieee-data of an extracted Debian ieee-data package.
IEEE_DATA_DIR ?= /usr/share/ieee-data
IEEE_DATA_VERSION ?= $(shell dpkg-query -W -f='$${Version}' ieee-data 2>/dev/null)

.PHONY: oui
oui: ## Refresh the embedded OUI snapshot: make oui IEEE_DATA_DIR=<dir> IEEE_DATA_VERSION=<ver>
	@test -n "$(IEEE_DATA_VERSION)" || { echo "set IEEE_DATA_VERSION (the ieee-data package version)"; exit 1; }
	@$(GO) run ./cmd/ouigen -dir "$(IEEE_DATA_DIR)" -source "ieee-data $(IEEE_DATA_VERSION)"

# ─── Model catalog generators ───────────────────────────────────────────────

export ROBOROCK_COMMIT APPLEDB_COMMIT MODEL_COMMIT

MODEL_SOURCES := roborock appledb
MODEL_GENERATE := $(addsuffix -generate,$(MODEL_SOURCES))
MODEL_REFRESH := $(addsuffix -refresh,$(MODEL_SOURCES))
MODEL_CHECK := $(addsuffix -check,$(MODEL_SOURCES))

.PHONY: $(MODEL_GENERATE) $(MODEL_REFRESH) $(MODEL_CHECK) model-codes-check
$(MODEL_GENERATE): %-generate:
	@python3 -B scripts/$*/generate.py generate

$(MODEL_REFRESH): %-refresh:
	@scripts/$*/refresh.sh "$${MODEL_COMMIT:-$${$(if $(filter roborock,$*),ROBOROCK_COMMIT,APPLEDB_COMMIT)}}"

$(MODEL_CHECK): %-check:
	@python3 -B scripts/$*/generate.py check
	@python3 -B -m unittest discover -s scripts/$*

model-codes-check: $(MODEL_CHECK) ## Test model code generators and check generated files

# ─── Docs ────────────────────────────────────────────────────────────────────

.PHONY: product-docs
product-docs: ## Refresh the scoped catalog reference
	@$(GO) run ./cmd/productdocs

.PHONY: docs
docs: frontend-deps ## Generate Swagger/OpenAPI docs and regenerate the frontend API client
	@$(MAKE) --no-print-directory docs-generate

# Generation step without the `npm install` from frontend-deps, so docs-check
# cannot rewrite package-lock.json. Requires frontend/node_modules.
.PHONY: docs-generate
docs-generate:
	@cd docs && go tool -modfile=../tools/go.mod swag init -g swagger_docs.go \
		-d ./,../internal/api -o ./swagger --parseDependency --parseInternal
	@echo "✓ Swagger docs generated"
	@cd frontend && npm run generate-types
	@echo "✓ Frontend API client regenerated (src/api/generated.ts)"

# ─── CI / Workflows ─────────────────────────────────────────────────────────

# Read-only: fails instead of rewriting. docs-check regenerates swagger and the client,
# but any change it makes fails the drift check. Integration tests need the test
# DB and are not included; run `make test` for those.
# The checks run one after another even under -j: docs-check rewrites
# docs/swagger/docs.go and generated.ts, which the Go and frontend checks read.
CI_CHECKS := fmt-check vet lint tidy-check test-unit frontend-check model-codes-check docs-check

.PHONY: ci
ci: ## Read-only mirror of main.yml: fmt, vet, lint, tidy, unit tests, frontend, Roborock and swagger drift
	@for t in $(CI_CHECKS); do $(MAKE) --no-print-directory $$t || exit 1; done
	@echo "✓ CI checks passed"

.PHONY: fmt-check
fmt-check: ## Fail if any Go file needs gofmt -s (does not rewrite)
	@UNFORMATTED=$$(./scripts/gofmt.sh -s -l .) || exit 1; \
	if [ -n "$$UNFORMATTED" ]; then \
		echo "✗ Not gofmt -s formatted (run make fmt):"; echo "$$UNFORMATTED"; exit 1; \
	fi
	@echo "✓ Formatting OK"

.PHONY: tidy-check
tidy-check: ## Verify modules and fail if go mod tidy would change go.mod/go.sum (does not rewrite)
	@$(GO) mod verify
	@$(GO) mod tidy -diff || (echo "✗ go.mod/go.sum not tidy (run make deps)" && exit 1)
	@echo "✓ go.mod/go.sum tidy"

.PHONY: frontend-check
frontend-check: ## Run frontend lint, build and tests (needs npm ci --prefix frontend)
	@test -d frontend/node_modules \
		|| (echo "✗ frontend/node_modules missing (run npm ci --prefix frontend)" && exit 1)
	@npm run lint --prefix frontend
	@npm run build --prefix frontend
	@npm test --prefix frontend
	@echo "✓ Frontend checks passed"

.PHONY: docs-check
docs-check: docs-generate ## Regenerate swagger + frontend API client, fail if they differ from git
	@./scripts/docs-drift.sh
	@echo "✓ No swagger drift"

.PHONY: setup-hooks
setup-hooks: ## Install the repository git hooks (.githooks)
	@./scripts/setup-hooks.sh

.PHONY: dev-setup
dev-setup: deps frontend-deps setup-hooks ## Set up dev environment (install tools, deps and git hooks)
	@test -n "$(GOLANGCI_LINT_VERSION)" \
		|| (echo "Could not read the golangci-lint version from .github/workflows/main.yml" && exit 1)
	@if ! command -v golangci-lint >/dev/null 2>&1; then \
		echo "Installing golangci-lint $(GOLANGCI_LINT_VERSION)..."; \
		$(GOLANGCI_LINT_INSTALL); \
	elif [ "v$$(golangci-lint version --short 2>/dev/null)" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "⚠ golangci-lint $$(golangci-lint version --short 2>/dev/null) is installed; CI uses $(GOLANGCI_LINT_VERSION)."; \
		echo "  To install the CI version: $(GOLANGCI_LINT_INSTALL)"; \
	fi
	@echo ""
	@echo "✓ Ready. Run 'make dev' to start developing."
