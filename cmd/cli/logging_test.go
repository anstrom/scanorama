package cli

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/logging"
)

// runInProcess runs the CLI with args through cobra, as the binary does, and returns
// what it wrote to stdout and stderr.
func runInProcess(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	origStdout, origStderr := os.Stdout, os.Stderr
	origCfg, origVerbose, origSettingsOutput := cfgFile, verbose, settingsOutput
	origLogger, origSlog := logging.Default(), slog.Default()
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "stdout"))
	require.NoError(t, err)
	errOut, err := os.Create(filepath.Join(dir, "stderr"))
	require.NoError(t, err)
	t.Cleanup(func() {
		os.Stdout, os.Stderr = origStdout, origStderr
		cfgFile, verbose, settingsOutput = origCfg, origVerbose, origSettingsOutput
		logging.SetDefault(origLogger)
		slog.SetDefault(origSlog)
		rootCmd.SetArgs(nil)
		viper.Reset()
		_ = out.Close()
		_ = errOut.Close()
	})

	os.Stdout, os.Stderr = out, errOut
	rootCmd.SetArgs(args)
	err = rootCmd.Execute()
	os.Stdout, os.Stderr = origStdout, origStderr
	require.NoError(t, err)
	return readIfExists(t, out.Name()), readIfExists(t, errOut.Name())
}

// serveSettings points client commands at a server with no settings.
func serveSettings(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/admin/settings", r.URL.Path)
		writeTestJSON(w, http.StatusOK, map[string]any{"settings": []any{}})
	}))
	t.Cleanup(server.Close)
	t.Setenv(serverURLEnv, server.URL)
	t.Setenv("SCANORAMA_API_KEY", "sk_test")
}

func TestClientCommand_VerboseLogsStayOffStdout(t *testing.T) {
	serveSettings(t)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	writeLoggingConfig(t, cfgPath, "stdout")

	stdout, stderr := runInProcess(t, "settings", "get", "-o", "json", "-v", "--config", cfgPath)

	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &result), "stdout is not JSON: %s", stdout)
	assert.Equal(t, []any{}, result["settings"])
	assert.Contains(t, stderr, "Structured logging initialized")
}

func TestRoleOf(t *testing.T) {
	for args, want := range map[string]commandRole{
		"api":                 roleServer,
		"daemon start":        roleServer,
		"mcp":                 roleProtocol,
		"daemon":              roleClient,
		"daemon status":       roleClient,
		"daemon stop":         roleClient,
		"hosts":               roleClient,
		"setup":               roleClient,
		"apikeys list":        roleClient,
		"networks exclusions": roleClient,
	} {
		cmd, _, err := rootCmd.Find(strings.Fields(args))
		require.NoError(t, err, args)
		assert.Equal(t, want, roleOf(cmd), args)
	}
}

// A command with a PersistentPreRun of its own would log wherever the default
// logger does, which is stdout.
func TestNoCommandReplacesTheLoggingSetup(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			assert.Nil(t, sub.PersistentPreRun, sub.CommandPath())
			assert.Nil(t, sub.PersistentPreRunE, sub.CommandPath())
			walk(sub)
		}
	}
	walk(rootCmd)
}

// The log file belongs to the server: a client command that creates it, as
// root for one, can leave a file the service user cannot write to.
func TestClientCommand_LeavesTheLogFileAlone(t *testing.T) {
	serveSettings(t)
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	for name, output := range map[string]string{
		"a file":                  filepath.Join(dir, "server.log"),
		"a file that cannot open": filepath.Join(blocker, "server.log"),
	} {
		t.Run(name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			writeLoggingConfig(t, cfgPath, output)

			_, stderr := runInProcess(t, "settings", "get", "-v", "--config", cfgPath)

			assert.NoFileExists(t, output)
			assert.NotContains(t, stderr, "Warning")
			assert.Contains(t, stderr, "Structured logging initialized")
		})
	}
}

func TestServerCommands_LogToTheConfiguredFile(t *testing.T) {
	t.Setenv("SCANORAMA_SECRET_KEY", "")
	require.NoError(t, os.Unsetenv("SCANORAMA_SECRET_KEY"))
	origAPI, origDaemon := apiCmd.RunE, daemonStartCmd.Run
	t.Cleanup(func() { apiCmd.RunE, daemonStartCmd.Run = origAPI, origDaemon })
	// Stand in for the running service: log once after the command's setup.
	apiCmd.RunE = func(*cobra.Command, []string) error {
		slog.Info("server running")
		return nil
	}
	daemonStartCmd.Run = func(*cobra.Command, []string) { slog.Info("server running") }

	for _, args := range [][]string{{"api"}, {"daemon", cmdStart}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := t.TempDir()
			cfgPath, logPath := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "server.log")
			writeLoggingConfig(t, cfgPath, logPath)

			stdout, _ := runInProcess(t, append(args, "--config", cfgPath)...)

			assert.Empty(t, stdout)
			assert.Contains(t, readIfExists(t, logPath), "server running")
		})
	}
}

// A server whose log file cannot be opened says so and runs, logging to stdout.
func TestServerCommands_FallBackToStdout(t *testing.T) {
	t.Setenv("SCANORAMA_SECRET_KEY", "")
	require.NoError(t, os.Unsetenv("SCANORAMA_SECRET_KEY"))
	origAPI := apiCmd.RunE
	t.Cleanup(func() { apiCmd.RunE = origAPI })
	apiCmd.RunE = func(*cobra.Command, []string) error {
		slog.Info("server running")
		return nil
	}
	dir := t.TempDir()
	blocker, cfgPath := filepath.Join(dir, "blocker"), filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	writeLoggingConfig(t, cfgPath, filepath.Join(blocker, "server.log"))

	stdout, stderr := runInProcess(t, "api", "--config", cfgPath)

	assert.Contains(t, stderr, "Warning: failed to initialize logging")
	assert.Contains(t, stdout, "server running")
}
