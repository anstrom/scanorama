package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/logging"
)

func TestApplyDaemonStartFlags_LogFileOverridesConfig(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	origLog := daemonLogFile
	t.Cleanup(func() { daemonLogFile = origLog })
	cmd.Flags().StringVar(&daemonLogFile, "log-file", "", "")
	require.NoError(t, cmd.Flags().Set("log-file", "/var/log/scanorama/daemon.log"))
	cfg := config.Default()
	cfg.Logging.Output = "stdout"

	applyDaemonStartFlags(cmd, cfg)

	assert.Equal(t, "/var/log/scanorama/daemon.log", cfg.Logging.Output)
	assert.Equal(t, "/var/log/scanorama/daemon.log", daemonLogPath(cfg))
}

func TestApplyDaemonStartFlags_UnsetLogFileKeepsConfig(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	origLog := daemonLogFile
	t.Cleanup(func() { daemonLogFile = origLog })
	cmd.Flags().StringVar(&daemonLogFile, "log-file", "", "")
	cfg := config.Default()
	cfg.Logging.Output = "/srv/scanorama/from-config.log"

	applyDaemonStartFlags(cmd, cfg)

	assert.Equal(t, "/srv/scanorama/from-config.log", daemonLogPath(cfg))
}

func TestDaemonLogPath(t *testing.T) {
	cases := map[string]string{
		"":                   "",
		"stdout":             "",
		"stderr":             "",
		"  ":                 "",
		"/var/log/scan.log":  "/var/log/scan.log",
		"logs/scanorama.log": "logs/scanorama.log",
	}
	for output, want := range cases {
		cfg := config.Default()
		cfg.Logging.Output = output
		assert.Equal(t, want, daemonLogPath(cfg), "output %q", output)
	}
}

func TestDaemonLogDesc(t *testing.T) {
	cfg := config.Default()
	cfg.Logging.Output = ""
	assert.Equal(t, "stdout", daemonLogDesc(cfg))
	cfg.Logging.Output = "/var/log/scan.log"
	assert.Equal(t, "/var/log/scan.log", daemonLogDesc(cfg))
}

func TestSetupDaemonLogging_CreatesFileAndRoutesSlog(t *testing.T) {
	orig := logging.Default()
	t.Cleanup(func() { logging.SetDefault(orig) })

	path := filepath.Join(t.TempDir(), "nested", "daemon.log")
	cfg := config.Default()
	cfg.Logging.Level = "info"
	cfg.Logging.Format = "text"

	f, err := setupDaemonLogging(cfg, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	_, err = f.WriteString("daemon line\n")
	require.NoError(t, err)
	logging.Info("structured line")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "daemon line")
	assert.Contains(t, string(data), "structured line")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(daemonLogFilePerm), info.Mode().Perm())
}

func TestSetupDaemonLogging_UnwritablePathFails(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	_, err := setupDaemonLogging(config.Default(), filepath.Join(blocker, "daemon.log"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "create log directory")
}
