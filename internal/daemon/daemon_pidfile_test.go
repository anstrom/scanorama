package daemon

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/config"
)

// A relative daemon.pid_file must not follow Start into the work directory:
// the CLI looks for it relative to where it was started.
func TestNew_RelativePIDFileResolvedBeforeChdir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cfg := config.Default()
	cfg.Daemon.PIDFile = "run/scanorama.pid"

	d := New(cfg)

	want, err := filepath.EvalSymlinks(dir)
	assert.NoError(t, err)
	got, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(d.pidFile)))
	assert.NoError(t, err)
	assert.Equal(t, want, got)
	assert.True(t, filepath.IsAbs(d.pidFile))
}
