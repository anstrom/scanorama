# Test Helpers for Scanorama

Shared helpers for the end-to-end tests in `test/` (skipped under `-short`).

## Database (`db.go`)

- `GetTestDatabaseConfigs` — candidate test databases, from `TEST_DB_*` env vars with
  defaults matching `make test-db-up` (port 5433)
- `IsDatabaseAvailable` — whether a config can be connected to
- `GetAvailableDatabase` — the first reachable candidate
- `ConnectToTestDatabase` — connects to it and returns the `*db.DB`

```go
database, cfg, err := helpers.ConnectToTestDatabase(ctx)
if err != nil {
    t.Skipf("no test database: %v", err)
}
defer database.Close()
```
