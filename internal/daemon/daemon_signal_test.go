package daemon

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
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
