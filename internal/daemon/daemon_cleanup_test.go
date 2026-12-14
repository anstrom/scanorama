package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
)

// ---------------------------------------------------------------------------
// cleanup – previously uncovered branches
// ---------------------------------------------------------------------------

// TestCleanup_WithPIDFile verifies that cleanup removes an existing PID file.
// The existing tests cover the nil-database / nil-apiServer path; here we
// ensure the PID-file removal branch (pidFile != "") is exercised.
func TestCleanup_WithPIDFile(t *testing.T) {
	d := newSilentDaemon(t)

	// Write a dummy PID file so the branch that calls os.Remove is taken.
	require.NoError(t, os.WriteFile(d.pidFile, []byte("12345"), 0o600))

	d.cleanup()

	_, err := os.Stat(d.pidFile)
	assert.True(t, os.IsNotExist(err), "cleanup must remove the PID file")
}

// TestCleanup_PIDFileAlreadyGone verifies cleanup does not panic when the
// PID file has already been removed (os.Remove will return an error that
// cleanup is expected to log and ignore gracefully).
func TestCleanup_PIDFileAlreadyGone(t *testing.T) {
	d := newSilentDaemon(t)
	// Do NOT create the file – cleanup should log the error and continue.
	assert.NotPanics(t, func() { d.cleanup() })
}

// TestCleanup_EmptyPIDFile verifies the branch where pidFile == "" is skipped.
func TestCleanup_EmptyPIDFile(t *testing.T) {
	d := newSilentDaemon(t)
	d.pidFile = "" // override so the removal branch is skipped
	assert.NotPanics(t, func() { d.cleanup() })
}

// TestCleanup_WithNilAPIServerAndNilDB verifies cleanup handles zero-value
// pointers without panicking.
func TestCleanup_WithNilAPIServerAndNilDB(t *testing.T) {
	d := newSilentDaemon(t)
	d.database = nil
	d.apiServer = nil
	assert.NotPanics(t, func() { d.cleanup() })
}

// ---------------------------------------------------------------------------
// createPIDFile – empty path early-return branch
// ---------------------------------------------------------------------------

func TestCreatePIDFile_EmptyPath_ReturnsNil(t *testing.T) {
	d := newSilentDaemon(t)
	d.pidFile = ""
	err := d.createPIDFile()
	assert.NoError(t, err, "createPIDFile with empty pidFile must return nil immediately")
}

// ---------------------------------------------------------------------------
// cleanup – with a non-running api.Server (covers the apiServer != nil branch)
// ---------------------------------------------------------------------------

// TestCleanup_WithAPIServer exercises the cleanup path where d.apiServer is
// non-nil.  We use a server that was never started so Stop() is a no-op and
// returns nil, covering the success log branch inside cleanup.
func TestCleanup_WithAPIServer(t *testing.T) {
	d := newSilentDaemon(t)

	apiCfg := config.Default()
	apiCfg.API.Enabled = true
	srv, err := api.New(apiCfg, nil)
	if err != nil {
		t.Skipf("api.New failed: %v", err)
	}
	d.apiServer = srv
	d.database = nil

	assert.NotPanics(t, func() { d.cleanup() })
	// After cleanup the PID file should be gone (it wasn't created, so Remove
	// will error – that's fine, cleanup must not panic).
}

// -----------------------------------------------------------------------------
// dropPrivileges — non-root and empty config branches
// -----------------------------------------------------------------------------

// TestDropPrivileges_EmptyUserAndGroup covers the immediate-return branch when
// neither User nor Group is configured.
func TestDropPrivileges_EmptyUserAndGroup(t *testing.T) {
	d := silentDaemon2(t, &config.Config{
		Daemon: config.DaemonConfig{User: "", Group: ""},
	})
	assert.NoError(t, d.dropPrivileges())
}

// TestDropPrivileges_NonRoot_SkipsPrivilegeDrop covers the os.Getuid() != 0
// branch: when not root the function logs a message and returns nil.
func TestDropPrivileges_NonRoot_SkipsPrivilegeDrop(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("test must run as non-root")
	}
	d := silentDaemon2(t, &config.Config{
		Daemon: config.DaemonConfig{User: "someuser", Group: "somegroup"},
	})
	assert.NoError(t, d.dropPrivileges())
}

// -----------------------------------------------------------------------------
// createPIDFile — directory creation failure
// -----------------------------------------------------------------------------

// TestCreatePIDFile_MkdirAllError covers the os.MkdirAll error branch inside
// createPIDFile. We point pidFile at a path whose parent is an existing file.
func TestCreatePIDFile_MkdirAllError(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "notadir")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))

	d := silentDaemon2(t, &config.Config{})
	d.pidFile = filepath.Join(blocker, "sub", "daemon.pid")

	err := d.createPIDFile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create PID file directory")
}

// -----------------------------------------------------------------------------
// cleanup — error branches
// -----------------------------------------------------------------------------

// We can't inject a fake api.Server that returns an error from Stop because
// the daemon's cleanup() checks d.apiServer != nil via a pointer comparison
// and api.Server is a concrete struct. Instead we confirm cleanup doesn't
// panic when Stop returns nil (happy path) and cover the database.Close error
// path separately via reconnect tests.

// TestCleanup_DatabaseNil verifies that cleanup skips the database close when
// d.database is nil and completes without panicking.
func TestCleanup_DatabaseNil(t *testing.T) {
	d := silentDaemon2(t, &config.Config{
		Daemon: config.DaemonConfig{PIDFile: ""},
	})
	d.database = nil
	d.apiServer = nil

	assert.NotPanics(t, func() { d.cleanup() })
}

// TestCleanup_APIServerStopLogsError exercises the apiServer.Stop error branch
// by injecting a real api.Server (never started) whose Stop is a no-op/nil,
// and separately verifies no panic regardless of Stop outcome.
func TestCleanup_APIServerNotNil(t *testing.T) {
	d := silentDaemon2(t, &config.Config{
		Daemon: config.DaemonConfig{PIDFile: ""},
	})

	srv, ok := tryFakeAPIServer(t)
	if !ok {
		t.Skip("api.New unavailable in this environment")
	}
	d.apiServer = srv
	d.database = nil

	assert.NotPanics(t, func() { d.cleanup() })
}
