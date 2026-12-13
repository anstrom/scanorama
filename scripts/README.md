# Scripts Directory

### `setup-hooks.sh`

Installs the repository git hooks from `.githooks/` (pre-commit: gofmt, go vet,
golangci-lint; pre-push: tests and swagger drift check).

```bash
make setup-hooks
```

Everything else is a `make` target — run `make help` for the full list
(`make dev-setup` installs tools, dependencies and hooks in one go).
