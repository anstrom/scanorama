package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

func TestSetLogFile_DaemonLogGoesToFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	f, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	d := New(config.Default())
	d.SetLogFile(f)
	d.logger.Println("hello from the daemon")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[daemon]")
	assert.Contains(t, string(data), "hello from the daemon")
}

func TestSetLogFile_NilKeepsStdout(t *testing.T) {
	d := New(config.Default())
	d.SetLogFile(nil)

	assert.Equal(t, os.Stdout, d.logger.Writer())
}
