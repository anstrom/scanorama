package daemon

import (
	"io"
	"log"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// newSilentDaemon returns a Daemon that writes all log output to /dev/null.
// It uses a minimal config that passes config.Validate() when the caller
// needs that (Database, Scanning, API, Logging all get their defaults through
// New, which just stores whatever config is passed in).
func newSilentDaemon(t *testing.T) *Daemon {
	t.Helper()
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			PIDFile: filepath.Join(t.TempDir(), "scanorama.pid"),
			WorkDir: t.TempDir(),
		},
	}
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)
	return d
}

// minimalValidConfig returns the smallest config that passes config.Validate().
func minimalValidConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Database.Host = "localhost"
	cfg.Database.Database = "scanorama"
	cfg.Database.Username = "scanorama"
	cfg.API.Enabled = false
	cfg.Daemon.PIDFile = filepath.Join(t.TempDir(), "test.pid")
	cfg.Daemon.WorkDir = t.TempDir()
	return cfg
}

// silentDaemon2 is newSilentDaemon for a config the caller supplies.
func silentDaemon2(t *testing.T, cfg *config.Config) *Daemon {
	t.Helper()
	d := New(cfg)
	d.logger = log.New(io.Discard, "", 0)
	return d
}

// tryFakeAPIServer returns a minimal *api.Server obtained via api.New with a
// nil DB, or false when api.New fails.
func tryFakeAPIServer(t *testing.T) (*api.Server, bool) {
	t.Helper()
	cfg := config.Default()
	cfg.API.Enabled = true
	srv, err := api.New(cfg, nil)
	if err != nil {
		return nil, false
	}
	return srv, true
}

// -----------------------------------------------------------------------------
// small utility
// -----------------------------------------------------------------------------

func itoa(n int) string {
	return strconv.Itoa(n)
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}
