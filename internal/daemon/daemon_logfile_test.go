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

// The daemon's lines follow logging.output from the start; a log file is set
// afterwards, with SetLogFile.
func TestNew_LoggerFollowsLoggingOutput(t *testing.T) {
	for output, want := range map[string]*os.File{
		"":                  os.Stdout,
		"stdout":            os.Stdout,
		"stderr":            os.Stderr,
		"/var/log/scan.log": os.Stdout,
	} {
		cfg := config.Default()
		cfg.Logging.Output = output

		assert.Same(t, want, New(cfg).logger.Writer(), "output %q", output)
	}
}

func TestStandardStream_AnyCase(t *testing.T) {
	assert.Same(t, os.Stderr, StandardStream("STDERR"))
	assert.Same(t, os.Stdout, StandardStream("Stdout"))
}
