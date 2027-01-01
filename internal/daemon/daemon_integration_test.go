//go:build integration

package daemon

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// -----------------------------------------------------------------------------
// Integration test DB helper — mirrors the pattern in internal/db/hosts_repository_test.go
// but lives here so the daemon package tests don't import test-only db internals.
// -----------------------------------------------------------------------------

func integrationDBConfig(t *testing.T) db.Config {
	t.Helper()
	return db.Config{
		Host:            intEnvOrDefault("TEST_DB_HOST", "localhost"),
		Port:            intEnvIntOrDefault("TEST_DB_PORT", 5433),
		Database:        intEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
		Username:        intEnvOrDefault("TEST_DB_USER", "test_user"),
		Password:        intEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
		SSLMode:         "disable",
		MaxOpenConns:    2,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: time.Minute,
	}
}

// connectIntegrationDB connects to the live test database, skipping the test
// if none is reachable (keeps the integration suite green when Postgres is absent).
func connectIntegrationDB(t *testing.T) *db.DB {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	cfg := integrationDBConfig(t)
	database, err := db.ConnectAndMigrate(context.Background(), &cfg)
	if err != nil {
		// Migrations may already be applied by a parallel test run — fall back.
		database, err = db.Connect(context.Background(), &cfg)
		if err != nil {
			t.Skipf("skipping — could not connect to test database (%s:%d/%s): %v",
				cfg.Host, cfg.Port, cfg.Database, err)
			return nil
		}
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// createScratchDB creates a migrated database for one test, dropped when the
// test ends, and returns its name.
func createScratchDB(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	admin := connectIntegrationDB(t)
	cfg := integrationDBConfig(t)
	cfg.Database = fmt.Sprintf("scanorama_test_daemon_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(cfg.Database)); err != nil {
		t.Skipf("could not create a scratch database: %v", err)
	}
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, cfg.Database, t.Logf) })
	scratch, err := db.ConnectAndMigrate(ctx, &cfg)
	require.NoError(t, err)
	require.NoError(t, scratch.Close())
	return cfg.Database
}

// minimalDaemonCfg returns a *config.Config wired to the live test database.
// API is disabled so initAPIServer is a no-op.
func minimalDaemonCfg(t *testing.T) *config.Config {
	t.Helper()
	dbCfg := integrationDBConfig(t)
	cfg := config.Default()
	cfg.Database = dbCfg
	cfg.API.Enabled = false
	cfg.Daemon.PIDFile = filepath.Join(t.TempDir(), "daemon.pid")
	cfg.Daemon.WorkDir = "" // skip chdir
	cfg.Daemon.ShutdownTimeout = 3 * time.Second
	return cfg
}

// silentIntegrationDaemon builds a Daemon with a discarding logger.
func silentIntegrationDaemon(t *testing.T) *Daemon {
	t.Helper()
	d := New(minimalDaemonCfg(t))
	d.logger = log.New(io.Discard, "", 0)
	return d
}

func intEnvOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func intEnvIntOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// -----------------------------------------------------------------------------
// initDatabase
// -----------------------------------------------------------------------------

// TestIntegration_InitDatabase_Success verifies that initDatabase connects to
// the live test database and populates d.database.
func TestIntegration_InitDatabase_Success(t *testing.T) {
	// Ensure the DB is reachable before constructing the daemon.
	_ = connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	require.Nil(t, d.database, "database should be nil before initDatabase")

	err := d.initDatabase()
	require.NoError(t, err, "initDatabase must succeed against the live test database")
	require.NotNil(t, d.database, "database must be set after initDatabase")
	t.Cleanup(func() { _ = d.database.Close() })
}

// TestIntegration_InitDatabase_PingSucceeds verifies that the connection
// established by initDatabase is actually alive (Ping returns nil).
func TestIntegration_InitDatabase_PingSucceeds(t *testing.T) {
	_ = connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	require.NoError(t, d.initDatabase())
	t.Cleanup(func() { _ = d.database.Close() })

	err := d.database.Ping(d.ctx)
	assert.NoError(t, err, "Ping must succeed on a freshly-opened database connection")
}

// -----------------------------------------------------------------------------
// performHealthCheck — non-nil DB, Ping succeeds
// -----------------------------------------------------------------------------

// TestIntegration_PerformHealthCheck_DBConnected covers the d.database != nil
// → Ping succeeds path.  The health check should be a no-op (no reconnect).
func TestIntegration_PerformHealthCheck_DBConnected(t *testing.T) {
	database := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = database

	// Must not panic and must not attempt a reconnect (ctx is live, DB is healthy).
	assert.NotPanics(t, func() { d.performHealthCheck() })

	// Database reference must be unchanged (no reconnect was triggered).
	assert.Same(t, database, d.database,
		"performHealthCheck must not replace a healthy database connection")
}

// TestIntegration_PerformHealthCheck_DBPingFails covers the non-nil DB whose
// Ping returns an error, triggering reconnectDatabase. We simulate a failed
// Ping by canceling the daemon's context so PingContext sees ctx.Err() and
// returns immediately. The subsequent reconnect attempt also fails (ctx is
// cancelled), so the whole health check completes quickly without hanging.
func TestIntegration_PerformHealthCheck_DBPingFails(t *testing.T) {
	database := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = database

	// Cancel the context — Ping will observe ctx.Done and return an error.
	d.cancel()

	// Must not panic. reconnectDatabase will also bail out immediately because
	// ctx is already cancelled.
	assert.NotPanics(t, func() { d.performHealthCheck() })
}

// -----------------------------------------------------------------------------
// reconnectDatabase — success path
// -----------------------------------------------------------------------------

// TestIntegration_ReconnectDatabase_Success verifies that reconnectDatabase
// can re-establish a live connection and updates d.database.
func TestIntegration_ReconnectDatabase_Success(t *testing.T) {
	_ = connectIntegrationDB(t) // ensure DB reachable

	d := silentIntegrationDaemon(t)
	d.database = nil // start without a connection

	err := d.reconnectDatabase()
	require.NoError(t, err, "reconnectDatabase must succeed against the live test database")
	require.NotNil(t, d.database, "d.database must be set after successful reconnect")
	t.Cleanup(func() { _ = d.database.Close() })

	// Verify the new connection is live.
	assert.NoError(t, d.database.Ping(d.ctx))
}

// TestIntegration_ReconnectDatabase_KeepsExistingPool verifies that when
// d.database is already set, reconnectDatabase re-pings that pool instead of
// replacing it: the API server holds the same *db.DB.
func TestIntegration_ReconnectDatabase_KeepsExistingPool(t *testing.T) {
	existing := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = existing

	require.NoError(t, d.reconnectDatabase())
	assert.Same(t, existing, d.database, "the pool the API server holds must be kept")
	assert.NoError(t, existing.Ping(d.ctx), "the kept pool must still be open")
}

// -----------------------------------------------------------------------------
// cleanup — with a real database connection
// -----------------------------------------------------------------------------

// TestIntegration_Cleanup_ClosesDatabase verifies that cleanup closes a live
// database connection without panicking, and logs the error if Close fails.
func TestIntegration_Cleanup_ClosesDatabase(t *testing.T) {
	database := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = database
	d.apiServer = nil

	// Write a PID file so that branch is also exercised.
	require.NoError(t, d.createPIDFile())

	assert.NotPanics(t, func() { d.cleanup() })

	// PID file should be gone.
	_, err := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(err), "cleanup must remove the PID file")
}

// TestIntegration_Cleanup_AlreadyClosedDatabase verifies that cleanup handles
// a database whose underlying connection has already been closed (Close returns
// an error) without panicking.
func TestIntegration_Cleanup_AlreadyClosedDatabase(t *testing.T) {
	database := connectIntegrationDB(t)

	// Close it early so cleanup's database.Close() sees an error.
	_ = database.Close()

	d := silentIntegrationDaemon(t)
	d.database = database
	d.apiServer = nil
	d.pidFile = "" // skip PID file

	assert.NotPanics(t, func() { d.cleanup() })
}

// -----------------------------------------------------------------------------
// dumpStatus — non-nil DB, Ping succeeds (covers "CONNECTED" log branch)
// -----------------------------------------------------------------------------

// TestIntegration_DumpStatus_DBConnected covers the d.database != nil → Ping
// succeeds → "Database Status: CONNECTED" branch in dumpStatus.
func TestIntegration_DumpStatus_DBConnected(t *testing.T) {
	database := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = database

	assert.Contains(t, statusDump(d), "Database Status: CONNECTED\n")
}

// TestIntegration_DumpStatus_DBDisconnected covers the d.database != nil →
// Ping fails → "Database Status: DISCONNECTED" branch.
func TestIntegration_DumpStatus_DBDisconnected(t *testing.T) {
	database := connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)
	d.database = database

	// Cancel context so PingContext returns immediately with an error.
	d.cancel()

	assert.Contains(t, statusDump(d), "Database Status: DISCONNECTED (")
}

// -----------------------------------------------------------------------------
// Full Start → run → Stop lifecycle
// -----------------------------------------------------------------------------

// TestIntegration_Daemon_StartStop exercises the complete Start path with a
// real database: Validate → createPIDFile → setupSignalHandlers → initDatabase
// → initAPIServer (disabled) → run loop → Stop.
func TestIntegration_Daemon_StartStop(t *testing.T) {
	cfg := minimalDaemonCfg(t)
	// A started daemon classifies every host without a device type. In the
	// shared database those can be hosts another package is testing with.
	cfg.Database.Database = createScratchDB(t)
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)

	startErr := make(chan error, 1)
	go func() {
		startErr <- d.Start()
	}()

	// Give the daemon time to reach the run loop.
	time.Sleep(150 * time.Millisecond)

	// Verify it is running.
	assert.NoError(t, d.ctx.Err(), "daemon should be running after Start")

	// Stop the daemon and wait for Start to return.
	stopErr := d.Stop()
	assert.NoError(t, stopErr, "Stop must not return an error")

	select {
	case err := <-startErr:
		assert.NoError(t, err, "Start must return nil after a clean shutdown")
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return within 5 s after Stop was called")
	}

	// Start writes d.database on its own goroutine; read it only after Start
	// has returned so the channel receive orders the two accesses.
	assert.NotNil(t, d.database, "database should be initialized")

	// PID file should have been cleaned up.
	_, statErr := os.Stat(cfg.Daemon.PIDFile)
	assert.True(t, os.IsNotExist(statErr), "PID file must be removed after Stop")
}

// TestIntegration_Daemon_ContextCanceledAfterStop checks the context transitions on Stop.
func TestIntegration_Daemon_ContextCanceledAfterStop(t *testing.T) {
	_ = connectIntegrationDB(t)

	d := silentIntegrationDaemon(t)

	// Directly initialize the database so we can test cleanup without going
	// through the full Start path (avoids the blocking run loop).
	require.NoError(t, d.initDatabase())
	t.Cleanup(func() { _ = d.Stop() })

	assert.NoError(t, d.ctx.Err())

	d.Stop()

	assert.Error(t, d.ctx.Err())
}

// TestIntegration_Daemon_StopWhileMigrating calls Stop while Start is blocked
// inside migrations, as when a signal arrives during a slow startup. A
// transaction holding an ACCESS EXCLUSIVE lock on schema_migrations makes the
// migrator's read of applied migrations wait, so Start parks deterministically
// in initDatabase. When another package is migrating the shared database at the
// same time, that package holds the migration advisory lock while it waits on
// our table lock, so the daemon queues on the advisory lock instead. Either
// wait parks Start in initDatabase. Stop must return promptly (not after ShutdownTimeout), Start
// must fail its database init, and -race must see no concurrent access.
func TestIntegration_Daemon_StopWhileMigrating(t *testing.T) {
	holder := connectIntegrationDB(t) // migrated, so schema_migrations exists

	ctx := context.Background()
	tx, err := holder.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(ctx, "LOCK TABLE schema_migrations IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)

	// Tag the daemon's connections (lib/pq reads PGAPPNAME) so the wait below
	// matches its backend, not another package migrating the shared database.
	appName := fmt.Sprintf("daemon-stop-while-migrating-%d", os.Getpid())
	t.Setenv("PGAPPNAME", appName)

	cfg := minimalDaemonCfg(t)
	cfg.Daemon.ShutdownTimeout = time.Minute
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)
	// If the test fails early, cancel before the rollback above releases the
	// lock, or the daemon would finish starting on the shared database.
	t.Cleanup(d.cancel)

	startErr := make(chan error, 1)
	go func() { startErr <- d.Start() }()

	// Wait until the daemon's backend is queued behind our table lock, or
	// behind the migration advisory lock held by a migrator stuck on it.
	require.Eventually(t, func() bool {
		var waiting int
		qErr := holder.GetContext(ctx, &waiting, `
			SELECT count(*) FROM pg_locks l
			JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE (l.relation = 'schema_migrations'::regclass OR l.locktype = 'advisory')
			  AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
			  AND NOT l.granted
			  AND a.application_name = $1`, appName)
		return qErr == nil && waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "Start never blocked in migrations")

	stopErr := make(chan error, 1)
	go func() { stopErr <- d.Stop() }()

	select {
	case err := <-stopErr:
		assert.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return while Start was blocked in migrations")
	}

	select {
	case err := <-startErr:
		// lib/pq reports the cancel as its own error (57014) rather than
		// wrapping context.Canceled, so assert on the init failure instead.
		assert.ErrorContains(t, err, "failed to initialize database")
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after Stop")
	}

	assert.Nil(t, d.getDatabase(), "no connection may be published after Stop")
	_, statErr := os.Stat(cfg.Daemon.PIDFile)
	assert.True(t, os.IsNotExist(statErr), "PID file must be removed after Stop")
}
