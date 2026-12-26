package cli

import (
	"bytes"
	"io"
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
	cmd.Flags().StringVar(&daemonPidFile, "pid-file", "", "")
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

// The daemon writes no PID file then, so the CLI must not look at another one.
func TestResolveDaemonPIDFile_EmptyConfigMeansNoPIDFile(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	cfg := config.Default()
	cfg.Daemon.PIDFile = ""

	resolveDaemonPIDFile(cmd, cfg)

	assert.Empty(t, daemonPidFile)
}

func TestCheckForegroundOnly(t *testing.T) {
	var warn bytes.Buffer

	err := checkForegroundOnly(true, false, &warn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--background is no longer supported")

	warn.Reset()
	require.NoError(t, checkForegroundOnly(false, true, &warn))
	assert.Contains(t, warn.String(), "daemon.daemonize is ignored")

	warn.Reset()
	require.NoError(t, checkForegroundOnly(false, false, &warn))
	assert.Empty(t, warn.String())
}

// Service definitions written for earlier releases pass --background=false;
// it must parse and start, while --background=true must be refused. The flag
// set is the real command's, so dropping the flag or its check fails here.
func TestDaemonStart_BackgroundFlag(t *testing.T) {
	orig := daemonBackground
	t.Cleanup(func() {
		daemonBackground = orig
		require.NoError(t, daemonStartCmd.Flags().Set("background", "false"))
	})

	flag := daemonStartCmd.Flags().Lookup("background")
	require.NotNil(t, flag)
	assert.True(t, flag.Hidden)

	require.NoError(t, daemonStartCmd.ParseFlags([]string{"--background=false"}))
	assert.NoError(t, checkForegroundOnly(daemonBackground, false, io.Discard))

	require.NoError(t, daemonStartCmd.ParseFlags([]string{"--background=true"}))
	assert.Error(t, checkForegroundOnly(daemonBackground, false, io.Discard))
}

func TestDaemon_HasNoRestartCommand(t *testing.T) {
	for _, c := range daemonCmd.Commands() {
		assert.NotEqual(t, "restart", c.Name())
	}
}

// stop and status read the PID file from the config the CLI was pointed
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

	cfg, err := resolvePIDFileFromConfig(cmd)

	require.NoError(t, err)
	assert.NotNil(t, cfg)
	assert.Equal(t, "/run/scanorama/test-resolve.pid", daemonPidFile)
}

// Without a config there is no way to know where the daemon keeps its PID
// file; a guess reported a running daemon as stopped.
func TestResolvePIDFileFromConfig_UnloadableConfig(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	orig := viper.ConfigFileUsed()
	viper.SetConfigFile(filepath.Join(t.TempDir(), "missing.yaml"))
	t.Cleanup(func() { viper.SetConfigFile(orig) })

	_, err := resolvePIDFileFromConfig(cmd)
	require.ErrorContains(t, err, "--pid-file")

	require.NoError(t, cmd.Flags().Set("pid-file", "/tmp/from-flag.pid"))
	cfg, err := resolvePIDFileFromConfig(cmd)
	require.NoError(t, err)
	assert.Nil(t, cfg)
	assert.Equal(t, "/tmp/from-flag.pid", daemonPidFile)
}

func TestResolvePIDFileFromConfig_EmptyPIDFile(t *testing.T) {
	cmd := newDaemonFlagCmd(t)
	require.NoError(t, cmd.Flags().Set("pid-file", ""))

	_, err := resolvePIDFileFromConfig(cmd)

	require.ErrorContains(t, err, "daemon.pid_file is empty")
}
