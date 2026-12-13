package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// newDaemonFlagCmd mirrors the daemon start flags on a throwaway command,
// bound to the same package variables, and restores them afterwards.
func newDaemonFlagCmd(t *testing.T) *cobra.Command {
	t.Helper()
	origPort, origPID := daemonPort, daemonPidFile
	t.Cleanup(func() { daemonPort, daemonPidFile = origPort, origPID })

	cmd := &cobra.Command{Use: "start"}
	cmd.Flags().IntVar(&daemonPort, "port", 8080, "")
	cmd.Flags().StringVar(&daemonPidFile, "pid-file", "/tmp/scanorama.pid", "")
	return cmd
}

func TestApplyDaemonStartFlags_DefaultsDeferToConfig(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	cfg := config.Default()
	cfg.API.Port = 7000
	cfg.Daemon.PIDFile = "/run/scanorama/from-config.pid"

	applyDaemonStartFlags(cmd, cfg)

	assert.Equal(t, 7000, cfg.API.Port, "an unset --port must not override the config")
	assert.Equal(t, "/run/scanorama/from-config.pid", daemonPidFile,
		"the CLI must check the PID file the daemon writes")
}

func TestApplyDaemonStartFlags_ExplicitFlagsOverrideConfig(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	require.NoError(t, cmd.Flags().Set("port", "9999"))
	require.NoError(t, cmd.Flags().Set("pid-file", "/tmp/from-flag.pid"))
	cfg := config.Default()
	cfg.API.Port = 7000
	cfg.Daemon.PIDFile = "/run/scanorama/from-config.pid"

	applyDaemonStartFlags(cmd, cfg)

	assert.Equal(t, 9999, cfg.API.Port)
	assert.Equal(t, "/tmp/from-flag.pid", cfg.Daemon.PIDFile, "the daemon must write the PID file the CLI checks")
	assert.Equal(t, "/tmp/from-flag.pid", daemonPidFile)
}

func TestResolveDaemonPIDFile_EmptyConfigKeepsFlagDefault(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	cfg := config.Default()
	cfg.Daemon.PIDFile = ""

	resolveDaemonPIDFile(cmd, cfg)

	assert.Equal(t, "/tmp/scanorama.pid", daemonPidFile)
}

func TestApplyDaemonStartFlags_Background(t *testing.T) {
	orig := daemonBackground
	t.Cleanup(func() { daemonBackground = orig })
	newCmd := func() *cobra.Command {
		cmd := newDaemonFlagCmd(t)
		cmd.Flags().BoolVar(&daemonBackground, "background", false, "")
		return cmd
	}

	cfg := config.Default()
	cfg.Daemon.Daemonize = true
	applyDaemonStartFlags(newCmd(), cfg)
	assert.True(t, cfg.Daemon.Daemonize, "without --background the config's daemonize stays in effect")

	cmd := newCmd()
	require.NoError(t, cmd.Flags().Set("background", "true"))
	cfg = config.Default()
	applyDaemonStartFlags(cmd, cfg)
	assert.True(t, cfg.Daemon.Daemonize, "--background must actually daemonize")

	cmd = newCmd()
	require.NoError(t, cmd.Flags().Set("background", "false"))
	cfg = config.Default()
	cfg.Daemon.Daemonize = true
	applyDaemonStartFlags(cmd, cfg)
	assert.False(t, cfg.Daemon.Daemonize, "--background=false must override daemonize in the config")
}

func TestDaemonStartBackgroundDefaultsToForeground(t *testing.T) {
	assert.Equal(t, "false", daemonStartCmd.Flags().Lookup("background").DefValue,
		"plain 'daemon start' runs in the foreground, as systemd expects")
	assert.Equal(t, "false", daemonRestartCmd.Flags().Lookup("background").DefValue)
}

// stop/status/restart read the PID file from the config the CLI was pointed
// at, when --pid-file is not given.
func TestResolvePIDFileFromConfig_UsesConfigPIDFile(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	cfgFile := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte(`
database:
  host: localhost
  username: u
  database: d
daemon:
  pid_file: /run/scanorama/test-resolve.pid
`), 0o600))
	orig := viper.ConfigFileUsed()
	viper.SetConfigFile(cfgFile)
	t.Cleanup(func() { viper.SetConfigFile(orig) })

	resolvePIDFileFromConfig(cmd)

	assert.Equal(t, "/run/scanorama/test-resolve.pid", daemonPidFile)
}

func TestResolvePIDFileFromConfig_UnloadableConfigKeepsFlagDefault(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	orig := viper.ConfigFileUsed()
	viper.SetConfigFile(filepath.Join(t.TempDir(), "missing.yaml"))
	t.Cleanup(func() { viper.SetConfigFile(orig) })

	resolvePIDFileFromConfig(cmd)

	assert.Equal(t, "/tmp/scanorama.pid", daemonPidFile)
}
