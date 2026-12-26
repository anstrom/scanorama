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

func TestMCPCommand_Flags(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"mcp"})
	require.NoError(t, err)
	assert.Equal(t, "mcp", cmd.Name())
	for _, name := range []string{"server", "allow-writes", "allow-scans", "allow-catalog-writes"} {
		f := cmd.Flags().Lookup(name)
		require.NotNil(t, f, name)
		if name != "server" {
			assert.Equal(t, "false", f.DefValue, "%s must be off by default", name)
		}
	}
}

func TestMCPServerAddress_PrefersTheFlag(t *testing.T) {
	old := mcpServerURL
	t.Cleanup(func() { mcpServerURL = old })
	mcpServerURL = "http://scanorama.lan:8080"
	got, err := mcpServerAddress()
	require.NoError(t, err)
	assert.Equal(t, "http://scanorama.lan:8080", got)
}

func TestRunMCP_RequiresAnAPIKey(t *testing.T) {
	old := mcpServerURL
	t.Cleanup(func() { mcpServerURL = old })
	mcpServerURL = "http://127.0.0.1:1"
	t.Setenv("SCANORAMA_API_KEY", "")
	t.Setenv("SCANORAMA_CLI_API_KEY", "")
	t.Setenv("SCANORAMA_API_KEY_FILE", "")
	err := runMCP(mcpCmd, nil)
	require.Error(t, err)
	for _, env := range []string{"SCANORAMA_API_KEY", "SCANORAMA_CLI_API_KEY", "SCANORAMA_API_KEY_FILE"} {
		assert.Contains(t, err.Error(), env, "the error names every way to give the key")
	}
}

func TestMCPCommand_SilencesUsageOnRuntimeErrors(t *testing.T) {
	assert.True(t, mcpCmd.SilenceUsage)
}

// TestMCP_VerboseLogsStayOffStdout pins that config initialization logs to
// stderr for scanorama mcp, whose stdout carries the protocol, even with -v,
// whatever logging.output says.
func TestMCP_VerboseLogsStayOffStdout(t *testing.T) {
	dir := t.TempDir()
	// A regular file where the log's directory should be: nothing below it
	// can be opened.
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	logFile := filepath.Join(dir, "scanorama.log")

	for name, output := range map[string]string{
		"stdout":                  "stdout",
		"a file that cannot open": filepath.Join(blocker, "scanorama.log"),
		"a file":                  logFile,
		"a missing config file":   "",
	} {
		t.Run(name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			if output != "" {
				writeLoggingConfig(t, cfgPath, output)
			}
			out := initOutput(t, []string{appName, "mcp", "-v", "--config", cfgPath}, cfgPath)
			assert.Empty(t, out, "nothing but the protocol may reach stdout")
		})
	}
	// A path can name stdout (/dev/stdout), so none is opened.
	assert.NoFileExists(t, logFile)
}

// writeLoggingConfig writes a config file that logs to output. It loads: a
// config that does not would take another path than the one under test.
func writeLoggingConfig(t *testing.T, path, output string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("database:\n  database: scanorama\n  username: scanorama\n"+
		"logging:\n  level: info\n  format: text\n  output: "+output+"\n"), 0o600))
	_, err := config.Load(path)
	require.NoError(t, err)
}

// initOutput initializes the config for args with -v, logs once, and returns
// what reached stdout.
func initOutput(t *testing.T, args []string, cfgPath string) string {
	t.Helper()
	oldArgs, oldCfg, oldVerbose := os.Args, cfgFile, verbose
	oldLogger := logging.Default()
	t.Cleanup(func() {
		os.Args, cfgFile, verbose = oldArgs, oldCfg, oldVerbose
		logging.SetDefault(oldLogger)
	})
	os.Args, cfgFile, verbose = args, cfgPath, true

	return captureStdout(t, func() {
		initConfig()
		logging.Info("after init")
	})
}

func TestStdoutReserved(t *testing.T) {
	assert.True(t, stdoutReserved([]string{"mcp", "-v"}))
	assert.True(t, stdoutReserved([]string{"--config", "x.yaml", "mcp"}))
	assert.False(t, stdoutReserved([]string{"hosts"}))
	assert.False(t, stdoutReserved(nil))
}

func TestMCPAPIKey_File(t *testing.T) {
	t.Setenv("SCANORAMA_API_KEY", "")
	t.Setenv("SCANORAMA_CLI_API_KEY", "")
	dir := t.TempDir()

	t.Setenv(apiKeyFileEnv, "relative/key")
	_, err := mcpAPIKey()
	assert.ErrorContains(t, err, "absolute path")

	t.Setenv(apiKeyFileEnv, filepath.Join(dir, "missing"))
	_, err = mcpAPIKey()
	assert.ErrorContains(t, err, "no such file")

	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	t.Setenv(apiKeyFileEnv, empty)
	_, err = mcpAPIKey()
	assert.ErrorContains(t, err, "empty or unreadable")

	good := filepath.Join(dir, "key")
	require.NoError(t, os.WriteFile(good, []byte("sk_test\n"), 0o600))
	t.Setenv(apiKeyFileEnv, good)
	key, err := mcpAPIKey()
	require.NoError(t, err)
	assert.Equal(t, "sk_test", key)
}
