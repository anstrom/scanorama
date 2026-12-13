package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// writeReloadConfig writes a loadable config file with the API disabled and
// returns its path.
func writeReloadConfig(t *testing.T) string {
	t.Helper()
	const cfgContent = `
database:
  host: localhost
  port: 5432
  username: testuser
  password: testpass
  database: testdb
api:
  enabled: false
`
	path := filepath.Join(t.TempDir(), "scanorama.yaml")
	require.NoError(t, os.WriteFile(path, []byte(cfgContent), DefaultFilePermissions))
	return path
}

// SIGHUP replaces d.config on the signal goroutine while the run loop and
// SIGUSR1 read it; -race flags any unsynchronised access.
func TestReloadConfiguration_ConcurrentWithReaders(t *testing.T) {
	cfg := config.Default()
	cfg.API.Enabled = false
	d := newTestDaemon(t)
	d.config = cfg
	d.SetConfigPath(writeReloadConfig(t))

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			d.dumpStatus()
		}
	}()
	for range 20 {
		require.NoError(t, d.reloadConfiguration())
	}
	wg.Wait()

	assert.NotSame(t, cfg, d.getConfig(), "reload must publish the new config")
}

// A SIGHUP that changes the API settings restarts the server. Start blocks
// until shutdown, so the restart must not run it on the signal goroutine, or
// later SIGTERMs are never handled. Cleanup must then stop the new server and
// wait for its goroutine.
func TestRestartAPIServer_DoesNotBlockAndCleanupStopsIt(t *testing.T) {
	d := newTestDaemon(t)
	d.config = config.Default()

	newCfg := config.Default()
	newCfg.API.Enabled = true
	newCfg.API.Host = "127.0.0.1"
	newCfg.API.Port = 0

	returned := make(chan struct{})
	go func() {
		d.restartAPIServer(newCfg)
		close(returned)
	}()
	waitClosed(t, returned, "restartAPIServer to return (it blocked the signal goroutine)")

	srv := d.getAPIServer()
	require.NotNil(t, srv, "the restarted server must be published")
	require.Eventually(t, srv.IsRunning, startStopWait, 10*time.Millisecond)

	d.cleanup()
	assert.False(t, srv.IsRunning(), "cleanup must stop the restarted server")

	drained := make(chan struct{})
	go func() {
		d.apiWG.Wait()
		close(drained)
	}()
	waitClosed(t, drained, "the API server goroutine to exit")
}

// Disabling the API on reload stops the server and unpublishes it.
func TestRestartAPIServer_DisabledUnpublishes(t *testing.T) {
	apiCfg := config.Default()
	apiCfg.API.Enabled = true
	srv, err := api.New(apiCfg, nil)
	require.NoError(t, err)

	d := newTestDaemon(t)
	d.config = config.Default()
	d.apiServer = srv

	newCfg := config.Default()
	newCfg.API.Enabled = false
	d.restartAPIServer(newCfg)

	assert.Nil(t, d.getAPIServer())
}

// SIGTERM/SIGINT only cancel the context, and nothing calls Stop in the CLI.
// Start must clean up on its own: close the database, remove the PID file,
// and only then close d.done.
func TestStart_ShutdownByCancel_CleansUp(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	mock.ExpectClose()

	d := newStartableDaemon(t, time.Minute)
	connected := make(chan struct{})
	d.connect = func(context.Context, *db.Config) (*db.DB, error) {
		close(connected)
		return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, nil
	}

	startErr := make(chan error, 1)
	go func() { startErr <- d.Start() }()
	waitClosed(t, connected, "Start to connect")

	d.cancel() // what the SIGTERM handler does

	require.NoError(t, waitErr(t, startErr, "Start"))
	select {
	case <-d.done:
	default:
		t.Fatal("d.done must be closed once Start returned")
	}
	_, statErr := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(statErr), "PID file must be removed")
	assert.NoError(t, mock.ExpectationsWereMet(), "database must be closed")
}

// A failed health check must not swap the pool the API server holds: reconnect
// re-pings the existing *db.DB until it answers, and never closes it.
func TestReconnectDatabase_KeepsExistingPool(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	mock.ExpectPing().WillReturnError(assert.AnError)
	mock.ExpectPing()
	mock.ExpectPing() // the caller's own ping afterwards: pool still open

	existing := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	d := newTestDaemon(t)
	d.database = existing
	d.reconnectBaseDelay = time.Millisecond
	d.connect = func(context.Context, *db.Config) (*db.DB, error) {
		t.Fatal("reconnect must not open a new pool while one exists")
		return nil, nil
	}

	require.NoError(t, d.reconnectDatabase())
	assert.Same(t, existing, d.getDatabase())
	require.NoError(t, existing.Ping(context.Background()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReconnectDatabase_ExistingPoolNeverAnswers(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	for range 5 {
		mock.ExpectPing().WillReturnError(assert.AnError)
	}

	d := newTestDaemon(t)
	d.database = &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	d.reconnectBaseDelay = time.Millisecond

	assert.ErrorIs(t, d.reconnectDatabase(), assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}
