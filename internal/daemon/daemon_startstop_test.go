package daemon

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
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

const startStopWait = 5 * time.Second

// newStartableDaemon returns a daemon whose Start passes validation and gets
// as far as initDatabase; the caller stubs d.connect.
func newStartableDaemon(t *testing.T, shutdownTimeout time.Duration) *Daemon {
	t.Helper()
	cfg := config.Default()
	cfg.Database.Database = "unused"
	cfg.Database.Username = "unused"
	cfg.API.Enabled = false
	cfg.Daemon.PIDFile = filepath.Join(t.TempDir(), "daemon.pid")
	cfg.Daemon.WorkDir = ""
	cfg.Daemon.Daemonize = false
	cfg.Daemon.ShutdownTimeout = shutdownTimeout
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)
	return d
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(startStopWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitErr(t *testing.T, ch <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(startStopWait):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

// Stop during a blocked initDatabase must not wait out ShutdownTimeout: Start
// gives up on the canceled context and closes d.done on its way out.
func TestStop_DuringInitDatabase_ReturnsWithoutTimeout(t *testing.T) {
	d := newStartableDaemon(t, time.Minute)
	entered := make(chan struct{})
	d.connect = func(ctx context.Context, _ *db.Config) (*db.DB, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}

	startErr := make(chan error, 1)
	go func() { startErr <- d.Start() }()
	waitClosed(t, entered, "Start to reach initDatabase")

	stopErr := make(chan error, 1)
	go func() { stopErr <- d.Stop() }()
	require.NoError(t, waitErr(t, stopErr, "Stop (it waited for ShutdownTimeout)"))

	assert.ErrorIs(t, waitErr(t, startErr, "Start"), context.Canceled)
	_, statErr := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(statErr), "PID file must be removed")
}

// When connect ignores cancellation, Stop times out and cleans up while Start
// is still connecting. The connection Start gets afterwards must be closed,
// not published, and the two goroutines must not race (run under -race).
func TestStop_TimeoutWhileConnecting_ClosesLateConnection(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	mock.ExpectClose()

	d := newStartableDaemon(t, 10*time.Millisecond)
	entered := make(chan struct{})
	release := make(chan struct{})
	d.connect = func(_ context.Context, _ *db.Config) (*db.DB, error) {
		close(entered)
		<-release
		return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, nil
	}

	startErr := make(chan error, 1)
	go func() { startErr <- d.Start() }()
	waitClosed(t, entered, "Start to reach initDatabase")

	require.NoError(t, d.Stop())
	_, statErr := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(statErr), "Stop's cleanup must remove the PID file")

	close(release)
	assert.ErrorIs(t, waitErr(t, startErr, "Start"), errDaemonStopped)
	assert.Nil(t, d.getDatabase(), "a connection opened after cleanup must not be published")
	assert.NoError(t, mock.ExpectationsWereMet(), "the late connection must be closed")
}

func TestCleanup_RunsOnce(t *testing.T) {
	d := newTestDaemon(t)
	require.NoError(t, os.WriteFile(d.pidFile, []byte("1"), DefaultFilePermissions))

	d.cleanup()
	_, statErr := os.Stat(d.pidFile)
	require.True(t, os.IsNotExist(statErr))

	// A second call must be a no-op: it must not remove a PID file that
	// another daemon wrote in the meantime.
	require.NoError(t, os.WriteFile(d.pidFile, []byte("2"), DefaultFilePermissions))
	d.cleanup()
	_, statErr = os.Stat(d.pidFile)
	assert.NoError(t, statErr, "second cleanup must not touch the PID file")
}

func TestSetAPIServer_RefusedAfterCleanup(t *testing.T) {
	d := newTestDaemon(t)
	d.cleanup()
	assert.ErrorIs(t, d.setAPIServer(nil), errDaemonStopped)
}

// Start returning early (before run) must still release a waiting Stop.
func TestStart_EarlyErrorClosesDone(t *testing.T) {
	d := newStartableDaemon(t, time.Minute)
	d.connect = func(context.Context, *db.Config) (*db.DB, error) {
		return nil, assert.AnError
	}

	assert.ErrorIs(t, d.Start(), assert.AnError)
	waitClosed(t, d.done, "d.done after Start returned")
}

// A reconnect that completes after cleanup must close the new connection and
// report the stop instead of publishing it.
func TestReconnectDatabase_AfterCleanup_ClosesNewConnection(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	mock.ExpectClose()

	d := newTestDaemon(t)
	d.connect = func(context.Context, *db.Config) (*db.DB, error) {
		return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, nil
	}
	d.cleanup()

	assert.ErrorIs(t, d.reconnectDatabase(), errDaemonStopped)
	assert.Nil(t, d.getDatabase())
	assert.NoError(t, mock.ExpectationsWereMet(), "the new connection must be closed")
}

func TestLaunchAPIServer_RefusedAfterShutdownBegan(t *testing.T) {
	apiCfg := config.Default()
	apiCfg.API.Enabled = true
	srv, err := api.New(apiCfg, nil)
	require.NoError(t, err)

	d := newTestDaemon(t)
	d.cancel()

	assert.ErrorIs(t, d.launchAPIServer(srv), errDaemonStopped)
	assert.Nil(t, d.getAPIServer(), "no API server may start once shutdown began")
	assert.False(t, srv.IsRunning())
}

// restartAPIServer after cleanup must not publish the new server.
func TestRestartAPIServer_AfterCleanup_NotPublished(t *testing.T) {
	d := newTestDaemon(t)
	d.cleanup()
	d.cancel() // the new server's Start returns as soon as ctx is done

	newCfg := config.Default()
	newCfg.API.Enabled = true
	newCfg.API.Host = "127.0.0.1"
	newCfg.API.Port = 0

	d.restartAPIServer(newCfg)
	assert.Nil(t, d.getAPIServer())
}

func TestInitAPIServer_AfterCancel_SkipsCreation(t *testing.T) {
	d := newTestDaemon(t)
	d.config = config.Default()
	d.config.API.Enabled = true
	d.cancel()

	assert.ErrorIs(t, d.initAPIServer(), context.Canceled)
	assert.Nil(t, d.getAPIServer())
}

// A PID file must not be written once cleanup has run, or nothing removes it.
func TestCreatePIDFile_AfterCleanup_Refused(t *testing.T) {
	d := newTestDaemon(t)
	d.cleanup()

	assert.ErrorIs(t, d.createPIDFile(), errDaemonStopped)
	_, statErr := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(statErr))
}
