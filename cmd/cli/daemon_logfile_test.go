package cli

import (
	"bytes"
	"cmp"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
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
	cfg.Logging.Output = "stdout"
	assert.Equal(t, "stdout", daemonLogDesc(cfg))
	cfg.Logging.Output = "stderr"
	assert.Equal(t, "stderr", daemonLogDesc(cfg))
	cfg.Logging.Output = "/var/log/scan.log"
	assert.Equal(t, "/var/log/scan.log", daemonLogDesc(cfg))
}

func TestSetupDaemonLogging_CreatesFileAndRoutesSlog(t *testing.T) {
	orig, origSlog := logging.Default(), slog.Default()
	t.Cleanup(func() { logging.SetDefault(orig); slog.SetDefault(origSlog) })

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
	slog.Info("package-level slog line")
	slog.Debug("below the configured level")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "daemon line")
	assert.Contains(t, string(data), "structured line")
	assert.Contains(t, string(data), "package-level slog line")
	assert.NotContains(t, string(data), "below the configured level")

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

// The server commands must apply the logging settings to slog's package-level
// functions, which discovery, database and config code logs through.
func TestServerCommands_RouteSlogToConfiguredLogger(t *testing.T) {
	orig, origSlog := logging.Default(), slog.Default()
	t.Cleanup(func() { logging.SetDefault(orig); slog.SetDefault(origSlog) })
	t.Setenv("SCANORAMA_SECRET_KEY", "")

	for _, cmd := range []*cobra.Command{apiCmd, daemonStartCmd} {
		slog.SetDefault(origSlog)
		var out bytes.Buffer
		handler := slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelError})
		logging.SetDefault(&logging.Logger{Logger: slog.New(handler)})

		_ = cmd.PreRunE(cmd, nil) // whatever it says about the empty key
		slog.Info("below the level")
		slog.Error("at the level")

		assert.NotContains(t, out.String(), "below the level", cmd.Name())
		assert.Contains(t, out.String(), "at the level", cmd.Name())
	}
}

// What daemon start logs before it sets up its own log file, such as the
// database check, must already go where --log-file says.
func TestDaemonStart_FirstMessagesFollowLogFileFlag(t *testing.T) {
	const message = "database check"
	for name, tc := range map[string]struct {
		configured, flag, want string // file names; "" is stdout
	}{
		"file over stdout":           {flag: "flag.log", want: "flag.log"},
		"file over configured file":  {configured: "config.log", flag: "flag.log", want: "flag.log"},
		"empty over configured file": {configured: "config.log"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := func(file string) string {
				if file == "" {
					return ""
				}
				return filepath.Join(dir, file)
			}
			configFile := filepath.Join(dir, "config.yaml")
			content := "database: {host: localhost, database: test, username: test, password: test}\n" +
				"logging: {output: " + cmp.Or(path(tc.configured), logOutputStdout) + "}\n"
			require.NoError(t, os.WriteFile(configFile, []byte(content), 0o600))
			stdout := captureDaemonStart(t, func() { slog.Info(message) },
				"--config", configFile, "--log-file="+path(tc.flag))

			for file, got := range map[string]string{
				"":           stdout,
				"config.log": readIfExists(t, path("config.log")),
				"flag.log":   readIfExists(t, path("flag.log")),
			} {
				if file == tc.want {
					assert.Contains(t, got, message, "destination %q", file)
				} else {
					assert.Empty(t, got, "destination %q", file)
				}
			}
		})
	}
}

// The daemon's own lines and daemon start's messages go to the stream
// logging.output names. With a log file, the lines go there and the messages
// stay on stdout.
func TestServeDaemon_FollowsLoggingOutput(t *testing.T) {
	const (
		daemonLine   = "[daemon] "
		startMessage = "\nStarting scanorama daemon...\n" // unlike the daemon's line, no prefix
		logDesc      = "  Log file: "
		logFile      = "daemon.log"
	)
	for name, tc := range map[string]struct {
		output                   string // logFile is a file in the test directory
		messagesTo, daemonLineTo string
	}{
		"stdout": {output: logOutputStdout, messagesTo: logOutputStdout, daemonLineTo: logOutputStdout},
		"empty":  {output: "", messagesTo: logOutputStdout, daemonLineTo: logOutputStdout},
		"stderr": {output: logOutputStderr, messagesTo: logOutputStderr, daemonLineTo: logOutputStderr},
		"file":   {output: logFile, messagesTo: logOutputStdout, daemonLineTo: logFile},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := fakeDatabaseDir(t) // the daemon fails when it connects
			cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
			require.NoError(t, err)
			cfg.Daemon.WorkDir = "" // Start would change the test's directory
			cfg.Logging.Output = tc.output
			wantDesc := cmp.Or(tc.output, logOutputStdout)
			if tc.output == logFile {
				cfg.Logging.Output = filepath.Join(dir, logFile)
				wantDesc = cfg.Logging.Output
			}

			// Start registers these and never releases them: without this, SIGINT
			// and SIGTERM no longer end the test binary.
			t.Cleanup(func() {
				signal.Reset(syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2)
			})
			streams := captureStandardStreams(t)
			err = serveDaemon(&cobra.Command{}, cfg)
			require.ErrorContains(t, err, "starting daemon: ")

			got := streams()
			got[logFile] = readIfExists(t, filepath.Join(dir, logFile))
			assert.Contains(t, got[tc.messagesTo], startMessage)
			assert.Contains(t, got[tc.messagesTo], logDesc+wantDesc+"\n")
			assert.Contains(t, got[tc.daemonLineTo], daemonLine)
			assert.Contains(t, got[tc.daemonLineTo], "Connecting to database...")
			for destination, content := range got {
				if destination != tc.messagesTo {
					assert.NotContains(t, content, startMessage, "destination %q", destination)
					assert.NotContains(t, content, logDesc, "destination %q", destination)
				}
				if destination != tc.daemonLineTo {
					assert.NotContains(t, content, daemonLine, "destination %q", destination)
				}
			}
		})
	}
}

// A log file that cannot be opened ends daemon start before the daemon runs.
func TestServeDaemon_UnopenableLogFile(t *testing.T) {
	dir, _ := fakeDatabaseDir(t)
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	cfg.Daemon.WorkDir = "" // as above, should the daemon start after all
	blocker := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	cfg.Logging.Output = filepath.Join(blocker, "daemon.log")

	streams := captureStandardStreams(t)
	err = serveDaemon(&cobra.Command{}, cfg)
	got := streams()

	require.ErrorContains(t, err, "opening log file: create log directory: ")
	for destination, content := range got {
		assert.NotContains(t, content, "Starting scanorama daemon...", "destination %q", destination)
		assert.NotContains(t, content, "[daemon] ", "destination %q", destination)
		assert.NotContains(t, content, "Daemon stopped", "destination %q", destination)
	}
}

// captureStandardStreams sends os.Stdout and os.Stderr to files until the test
// ends, with verbose output on, and returns a function that reads what was
// written to each.
func captureStandardStreams(t *testing.T) func() map[string]string {
	t.Helper()
	orig, origSlog := logging.Default(), slog.Default()
	origStdout, origStderr, origVerbose := os.Stdout, os.Stderr, verbose
	dir := t.TempDir()
	stdout, err := os.Create(filepath.Join(dir, logOutputStdout))
	require.NoError(t, err)
	stderr, err := os.Create(filepath.Join(dir, logOutputStderr))
	require.NoError(t, err)
	restore := func() { os.Stdout, os.Stderr, verbose = origStdout, origStderr, origVerbose }
	t.Cleanup(func() {
		restore()
		logging.SetDefault(orig)
		slog.SetDefault(origSlog)
		_ = stdout.Close()
		_ = stderr.Close()
	})

	os.Stdout, os.Stderr, verbose = stdout, stderr, true
	return func() map[string]string {
		restore() // so that failed assertions are reported
		return map[string]string{
			logOutputStdout: readIfExists(t, stdout.Name()),
			logOutputStderr: readIfExists(t, stderr.Name()),
		}
	}
}

// captureDaemonStart runs "daemon start" with args through cobra, with run in
// place of the daemon itself, and returns what was written to stdout.
func captureDaemonStart(t *testing.T, run func(), args ...string) string {
	t.Helper()
	t.Setenv("SCANORAMA_SECRET_KEY", "")
	require.NoError(t, os.Unsetenv("SCANORAMA_SECRET_KEY"))
	orig, origSlog := logging.Default(), slog.Default()
	origStdout, origRun, origConfig := os.Stdout, daemonStartCmd.Run, cfgFile
	flag := daemonStartCmd.Flags().Lookup("log-file")
	stdout, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)
	t.Cleanup(func() {
		logging.SetDefault(orig)
		slog.SetDefault(origSlog)
		os.Stdout, daemonStartCmd.Run, cfgFile = origStdout, origRun, origConfig
		daemonLogFile, flag.Changed = "", false
		rootCmd.SetArgs(nil)
		viper.Reset()
		_ = stdout.Close()
	})

	os.Stdout = stdout
	daemonStartCmd.Run = func(*cobra.Command, []string) { run() }
	rootCmd.SetArgs(append([]string{"daemon", cmdStart}, args...))
	require.NoError(t, rootCmd.Execute())
	return readIfExists(t, stdout.Name())
}

func readIfExists(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	return string(data)
}

// An upper-case stream name is the stream, from the config and from --log-file.
func TestDaemonLog_StreamNameInAnyCase(t *testing.T) {
	cfg := &config.Config{}
	cfg.Logging.Output = "STDERR"

	assert.Empty(t, daemonLogPath(cfg))
	assert.Equal(t, logOutputStderr, daemonLogDesc(cfg))

	cmd := &cobra.Command{}
	cmd.Flags().StringVar(&daemonLogFile, "log-file", "", "")
	require.NoError(t, cmd.Flags().Set("log-file", "Stdout"))
	applyLogFileFlag(cmd, cfg)

	assert.Equal(t, logOutputStdout, cfg.Logging.Output)
}
