package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/config"
)

// ---------------------------------------------------------------------------
// dumpStatus – non-nil database branch (database != nil but Ping fails)
// ---------------------------------------------------------------------------

// TestDumpStatus_WithNilDatabase exercises the "Database Status: NOT CONFIGURED"
// branch (d.database == nil).
func TestDumpStatus_WithNilDatabase(t *testing.T) {
	d := newSilentDaemon(t)
	d.database = nil
	assert.NotPanics(t, func() { d.dumpStatus() })
}

// -----------------------------------------------------------------------------
// dumpStatus — non-nil DB and apiServer branches
// -----------------------------------------------------------------------------

// TestDumpStatus_NilDB covers the "Database Status: NOT CONFIGURED" log branch
// inside dumpStatus (the d.database == nil else branch).
func TestDumpStatus_NilDB(t *testing.T) {
	d := silentDaemon2(t, &config.Config{
		Daemon: config.DaemonConfig{WorkDir: "/tmp"},
		API:    config.APIConfig{Enabled: false},
	})
	d.database = nil

	assert.NotPanics(t, func() { d.dumpStatus() })
}

// TestDumpStatus_WithAPIServerEnabled covers the apiServer != nil && API.Enabled
// branch that logs "RUNNING on host:port".
func TestDumpStatus_WithAPIServerEnabled(t *testing.T) {
	srv, ok := tryFakeAPIServer(t)
	if !ok {
		t.Skip("api.New unavailable")
	}

	cfg := config.Default()
	cfg.API.Enabled = true
	d := silentDaemon2(t, cfg)
	d.apiServer = srv
	d.database = nil

	assert.NotPanics(t, func() { d.dumpStatus() })
}

// TestDumpStatus_WithAPIServerDisabled covers the else branch (apiServer nil or
// API.Enabled false) that logs "DISABLED".
func TestDumpStatus_WithAPIServerDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.API.Enabled = false
	d := silentDaemon2(t, cfg)
	d.apiServer = nil
	d.database = nil

	assert.NotPanics(t, func() { d.dumpStatus() })
}
