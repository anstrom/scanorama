package daemon

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// ---------------------------------------------------------------------------
// Start – early return on config.Validate() failure
// ---------------------------------------------------------------------------

// TestStart_FailsOnInvalidConfig verifies that Start returns an error
// (covering the Validate error path) when the config is missing required
// database fields.
func TestStart_FailsOnInvalidConfig(t *testing.T) {
	// config.Config{} has no DB host/name/user → Validate() fails.
	cfg := &config.Config{}
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)

	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "configuration validation failed")
}

// TestStart_FailsWhenWorkDirIsUnwritable exercises the os.MkdirAll error
// branch in Start (after Validate succeeds but the WorkDir cannot be created).
// We supply a valid config plus a WorkDir whose parent is a file (making
// MkdirAll fail).
func TestStart_FailsWhenWorkDirUnreachable(t *testing.T) {
	tmp := t.TempDir()

	// Create a *file* at a path so that MkdirAll("that-path/subdir") fails.
	blockingFile := filepath.Join(tmp, "not-a-dir")
	require.NoError(t, os.WriteFile(blockingFile, []byte("x"), 0o600))

	cfg := &config.Config{
		Database: db.Config{
			Host:     "localhost",
			Port:     5432,
			Database: "testdb",
			Username: "testuser",
		},
		API: config.APIConfig{
			Enabled: false,
		},
		Daemon: config.DaemonConfig{
			WorkDir: filepath.Join(blockingFile, "subdir"), // impossible path
		},
	}
	// Apply defaults that Validate expects.
	defaults := config.Default()
	cfg.Scanning = defaults.Scanning
	cfg.Logging = defaults.Logging

	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)

	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create working directory")
}

// ---------------------------------------------------------------------------
// Stop – shutdown-timeout branch
// ---------------------------------------------------------------------------

// TestStop_TimeoutBranch exercises the case where the done channel is never
// closed (because run() was never called) within the ShutdownTimeout.  We
// set a very short timeout so the test completes quickly.
func TestStop_TimeoutBranch(t *testing.T) {
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			PIDFile:         filepath.Join(t.TempDir(), "test.pid"),
			ShutdownTimeout: 10 * time.Millisecond, // very short
		},
	}
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)

	// We do NOT call run(), so d.done is never closed.
	// Stop should cancel the context, wait up to 10 ms, then proceed to cleanup.
	assert.NotPanics(t, func() {
		_ = d.Stop()
	})
}

// ---------------------------------------------------------------------------
// Stop – graceful path where d.done is already closed
// ---------------------------------------------------------------------------

// TestStop_GracefulPath exercises the `<-d.done` branch inside Stop.
// We close d.done manually before calling Stop so the select picks the
// graceful-shutdown case rather than the timeout case.
func TestStop_GracefulPath(t *testing.T) {
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			PIDFile:         filepath.Join(t.TempDir(), "test.pid"),
			ShutdownTimeout: 5 * time.Second, // generous timeout; done is pre-closed
		},
	}
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)

	// Simulate run() having completed: close the done channel.
	close(d.done)

	err := d.Stop()
	assert.NoError(t, err, "Stop must return nil on graceful shutdown")
}

// -----------------------------------------------------------------------------
// Start — additional branches
// -----------------------------------------------------------------------------

// TestStart_ValidationFailure covers the very first branch in Start: an
// invalid config causes Validate() to return an error before any side-effects.
func TestStart_ValidationFailure(t *testing.T) {
	// Empty config → validateDatabase fails (host is required).
	d := silentDaemon2(t, &config.Config{})
	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "configuration validation failed")
}

// TestStart_WorkDirCreationError covers the os.MkdirAll failure branch.
// We set WorkDir to a path whose parent is an existing regular file, which
// makes MkdirAll fail because a file is in the way.
func TestStart_WorkDirCreationError(t *testing.T) {
	cfg := minimalValidConfig(t)

	// Create a regular file where a directory is expected.
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))

	// WorkDir = blocker/subdir — MkdirAll cannot create subdir under a file.
	cfg.Daemon.WorkDir = filepath.Join(blocker, "subdir")

	d := silentDaemon2(t, cfg)
	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create working directory")
}

// TestStart_PIDFileError covers the createPIDFile failure path.
// We arrange for the PID file to already exist and contain the current PID,
// so checkExistingPID reports "already running".
func TestStart_PIDFileError(t *testing.T) {
	cfg := minimalValidConfig(t)
	cfg.Daemon.WorkDir = "" // skip WorkDir creation

	// Pre-write a PID file with the current (live) PID.
	require.NoError(t, os.WriteFile(cfg.Daemon.PIDFile, []byte(itoa(os.Getpid())), 0o600))

	d := silentDaemon2(t, cfg)
	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create PID file")
}

// TestStart_InitDatabaseError covers the initDatabase failure → cleanup path.
// A valid config (passes Validate) but unreachable DB host makes initDatabase
// return an error, which exercises the cleanup branch and returns.
func TestStart_InitDatabaseError(t *testing.T) {
	cfg := minimalValidConfig(t)
	cfg.Daemon.WorkDir = "" // skip WorkDir
	cfg.Database.Host = "127.0.0.1"
	cfg.Database.Port = 1 // port 1 is always refused quickly

	// Give the context a short timeout so ConnectAndMigrate doesn't block long.
	d := silentDaemon2(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	d.ctx = ctx

	err := d.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize database")
}
