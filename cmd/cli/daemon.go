// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"context"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/daemon"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

const (
	// Daemon operation constants.
	daemonStopProgressStep = 5 * time.Second        // show progress this often
	daemonStopPoll         = 200 * time.Millisecond // how often to look for the daemon's exit
	daemonKillWait         = 5 * time.Second        // wait after SIGKILL
	// daemonStopGrace is how much longer than daemon.shutdown_timeout to wait
	// before SIGKILL: the daemon still cleans up once its own limit is over.
	daemonStopGrace = 5 * time.Second
	// daemonStopMinLimit is the least shutdown time to allow for: the running
	// daemon may have been started with a higher daemon.shutdown_timeout than
	// the config file holds now.
	daemonStopMinLimit = 30 * time.Second

	statusLineLength = 30 // characters for status separator line

	daemonLogDirPerm  = 0o750
	daemonLogFilePerm = 0o600

	logOutputStdout = logging.OutputStdout
	logOutputStderr = logging.OutputStderr
)

var (
	daemonPidFile    string
	daemonLogFile    string
	daemonBackground bool
	daemonPort       int
)

// daemonCmd represents the daemon command.
var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run scanorama as a long-running service",
	Long: `Run scanorama as a long-running service that executes scheduled jobs,
serves the API and web UI, and reloads its configuration on SIGHUP.

The daemon runs in the foreground. Use systemd or another supervisor to keep
it running in the background and to restart it.`,
	Example: `  scanorama daemon start
  scanorama daemon stop
  scanorama daemon status`,
}

// daemonStartCmd represents the daemon start command.
var daemonStartCmd = &cobra.Command{
	Use:   cmdStart,
	Short: "Start the scanorama daemon",
	Long: `Start the scanorama daemon in the foreground. It processes scheduled
jobs and serves the API until it receives SIGINT or SIGTERM.`,
	Example: `  scanorama daemon start
  scanorama daemon start --port 8080 --log-file /var/log/scanorama.log`,
	PreRunE: prepareServerCommand,
	Run:     runDaemonStart,
}

// daemonStopCmd represents the daemon stop command.
var daemonStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the running scanorama daemon",
	Long: `Stop the currently running scanorama daemon service.
This will gracefully shut down the daemon and stop all background jobs.`,
	Example: `  scanorama daemon stop
  scanorama daemon stop --pid-file /var/run/scanorama.pid`,
	Run: runDaemonStop,
}

// daemonStatusCmd represents the daemon status command.
var daemonStatusCmd = &cobra.Command{
	Use:   cmdStatus,
	Short: "Check the status of the scanorama daemon",
	Long: `Check whether the scanorama daemon is currently running
and display information about its status and configuration.`,
	Example: `  scanorama daemon status
  scanorama daemon status --pid-file /var/run/scanorama.pid`,
	Run: runDaemonStatus,
}

func init() {
	rootCmd.AddCommand(daemonCmd)
	daemonCmd.AddCommand(daemonStartCmd)
	daemonCmd.AddCommand(daemonStopCmd)
	daemonCmd.AddCommand(daemonStatusCmd)

	// Persistent flags for all daemon commands
	daemonCmd.PersistentFlags().StringVar(&daemonPidFile, "pid-file", "",
		"File to store daemon process ID (default: daemon.pid_file from the config)")

	// Flags for start command
	daemonStartCmd.Flags().StringVar(&daemonLogFile, "log-file", "", "Path to log file (default: stdout)")
	// --background is accepted so service definitions that pass
	// --background=false keep working; true is rejected in runDaemonStart.
	daemonStartCmd.Flags().BoolVar(&daemonBackground, "background", false,
		"No longer supported: the daemon runs in the foreground")
	_ = daemonStartCmd.Flags().MarkHidden("background")
	daemonStartCmd.Flags().IntVar(&daemonPort, "port", 0, "Port for API server")

	// Add detailed descriptions
	daemonStartCmd.Flags().Lookup("log-file").Usage =
		"File for daemon logs, or stdout or stderr (empty = stdout; ./stderr is a file)"
	daemonStartCmd.Flags().Lookup("port").Usage =
		"Port number for daemon API server, 1-65535 (default: api.port from the config)"
}

func runDaemonStart(cmd *cobra.Command, _ []string) {
	// Setup configuration
	cfg, err := config.Load(getConfigFilePath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	applyDaemonStartFlags(cmd, cfg)
	if err := checkForegroundOnly(daemonBackground, cfg.Daemon.Daemonize, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// Check if daemon is already running
	if daemonPidFile != "" {
		if err := daemon.CheckNotRunning(daemonPidFile); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			fmt.Fprintf(os.Stderr, "Use 'scanorama daemon stop' to stop a running daemon\n")
			os.Exit(1)
		}
	}

	// Test database connection
	database, err := db.Connect(context.Background(), &cfg.Database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error connecting to database: %v\n", err)
		os.Exit(1)
	}
	// Ping database to ensure it's working
	if err := database.Ping(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "Database connection test failed: %v\n", err)
		if closeErr := database.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to close database connection: %v\n", closeErr)
		}
		os.Exit(1)
	}

	// Close database connection after testing - daemon will create its own connections
	if closeErr := database.Close(); closeErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to close database connection: %v\n", closeErr)
	}

	if err := serveDaemon(cmd, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error %v\n", err)
		os.Exit(1)
	}
}

// serveDaemon runs the daemon until it shuts down. Its messages go to stderr
// when logging.output names that, otherwise to stdout.
func serveDaemon(cmd *cobra.Command, cfg *config.Config) error {
	messages := daemon.StandardStream(cfg.Logging.Output)
	if verbose {
		_, _ = fmt.Fprintf(messages, "Starting daemon with configuration:\n")
		_, _ = fmt.Fprintf(messages, "  PID file: %s\n", daemonPidFile)
		_, _ = fmt.Fprintf(messages, "  Log file: %s\n", daemonLogDesc(cfg))
		_, _ = fmt.Fprintf(messages, "  API port: %d\n", cfg.API.Port)
	}

	// Pass build info through to the API server so handlers can report it correctly.
	api.SetBuildInfo(version, commit, buildTime)

	// Create and start daemon
	d := daemon.New(cfg)
	if logPath := daemonLogPath(cfg); logPath != "" {
		logFile, err := setupDaemonLogging(cfg, logPath)
		if err != nil {
			return fmt.Errorf("opening log file: %w", err)
		}
		// The daemon writes to logFile until the process exits.
		d.SetLogFile(logFile)
	}
	d.SetConfigPath(getConfigFilePath())
	// Keep explicit flags in effect when SIGHUP re-reads the config file.
	d.SetConfigOverride(func(c *config.Config) { applyDaemonStartFlags(cmd, c) })

	_, _ = fmt.Fprintf(messages, "Starting scanorama daemon...\n")
	// Start blocks until the daemon shuts down (SIGTERM/SIGINT) and has
	// cleaned up, PID file included, so there is nothing left to check here.
	if err := d.Start(); err != nil {
		return fmt.Errorf("starting daemon: %w", err)
	}
	_, _ = fmt.Fprintln(messages, "Daemon stopped")
	return nil
}

func runDaemonStop(cmd *cobra.Command, _ []string) {
	cfg, err := resolvePIDFileFromConfig(cmd)
	if err == nil {
		err = stopDaemon(os.Stdout, daemonPidFile, daemonStopTimeout(cfg))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// daemonStopTimeout returns how long daemon stop waits before SIGKILL.
func daemonStopTimeout(cfg *config.Config) time.Duration {
	return addDuration(max(cfg.GetShutdownTimeout(), daemonStopMinLimit), daemonStopGrace)
}

// stopDaemon stops the daemon that pidFile names: SIGTERM first, SIGKILL if
// it is still running after timeout. It never signals a process
// that is not a scanorama daemon.
func stopDaemon(out io.Writer, pidFile string, timeout time.Duration) error {
	pid, err := daemon.ReadPIDFile(pidFile)
	if errors.Is(err, os.ErrNotExist) {
		_, _ = fmt.Fprintf(out, "Daemon is not running (no PID file found at %s)\n", pidFile)
		return nil
	}
	if err != nil {
		return err
	}

	// Get a handle on the process before identifying it: signals sent through
	// the handle cannot reach another process that reuses the PID.
	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("find daemon process: %w", err)
	}
	running, err := daemon.IsDaemonProcess(pid)
	if err != nil {
		return err
	}
	if !running {
		_, _ = fmt.Fprintf(out, "Daemon is not running (stale PID file %s: PID %d is not a scanorama daemon)\n",
			pidFile, pid)
		return nil
	}

	_, _ = fmt.Fprintf(out, "Stopping daemon (PID %d)...\n", pid)
	if err := process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("send stop signal to daemon: %w", err)
	}

	return waitForDaemonExit(out, pid, process, timeout)
}

// waitForDaemonExit waits up to timeout for the daemon to exit, then kills it.
func waitForDaemonExit(out io.Writer, pid int, process *os.Process, timeout time.Duration) error {
	exited, err := daemonExits(out, pid, timeout)
	if err != nil {
		return err
	}
	if exited {
		_, _ = fmt.Fprintln(out, "Daemon stopped successfully")
		return nil
	}

	_, _ = fmt.Fprintln(out, "Daemon did not stop gracefully, sending SIGKILL...")
	if err := process.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("force-kill daemon: %w", err)
	}
	exited, err = daemonExits(out, pid, daemonKillWait)
	if err != nil {
		return err
	}
	if !exited {
		return errors.New("failed to stop daemon")
	}
	_, _ = fmt.Fprintln(out, "Daemon force-stopped")
	return nil
}

// daemonExits reports whether the daemon exits within timeout, and shows the
// progress of a long wait.
func daemonExits(out io.Writer, pid int, timeout time.Duration) (bool, error) {
	start := time.Now()
	nextProgress := daemonStopProgressStep
	for {
		running, err := daemon.IsDaemonProcess(pid)
		if err != nil || !running {
			return !running && err == nil, err
		}
		waited := time.Since(start)
		if waited >= timeout {
			return false, nil
		}
		if waited >= nextProgress {
			_, _ = fmt.Fprintf(out, "Waiting for daemon to stop... (%d seconds)\n", int(waited.Seconds()))
			nextProgress += daemonStopProgressStep
		}
		time.Sleep(daemonStopPoll)
	}
}

func runDaemonStatus(cmd *cobra.Command, _ []string) {
	_, err := resolvePIDFileFromConfig(cmd)
	if err == nil {
		err = printDaemonStatus(os.Stdout, daemonPidFile)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// printDaemonStatus reports whether the daemon that pidFile names is running.
// It returns an error when that cannot be determined.
func printDaemonStatus(out io.Writer, pidFile string) error {
	pid, err := daemon.ReadPIDFile(pidFile)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return fmt.Errorf("daemon status unknown: %w", err)
	}
	running := false
	if !missing {
		if running, err = daemon.IsDaemonProcess(pid); err != nil {
			return fmt.Errorf("daemon status unknown: %w", err)
		}
	}

	_, _ = fmt.Fprintln(out, "Scanorama Daemon Status")
	_, _ = fmt.Fprintln(out, strings.Repeat("=", statusLineLength))
	if missing {
		_, _ = fmt.Fprintf(out, "Status: Not running\nPID file: %s (not found)\n", pidFile)
		return nil
	}
	if !running {
		_, _ = fmt.Fprintf(out, "Status: Not running\nPID file: %s (stale: PID %d is not a scanorama daemon)\n",
			pidFile, pid)
		return nil
	}

	_, _ = fmt.Fprintf(out, "Status: Running\nPID: %d\nPID file: %s\n", pid, pidFile)

	// Get additional info if available
	if info, err := os.Stat(pidFile); err == nil {
		_, _ = fmt.Fprintf(out, "Started: %s\n", info.ModTime().Format(timeFormatSeconds))
		_, _ = fmt.Fprintf(out, "Uptime: %s\n", formatDuration(time.Since(info.ModTime())))
	}

	// Try to get daemon info via API (if available)
	// This would require the daemon to expose a status endpoint
	if cfg, err := config.Load(getConfigFilePath()); err == nil {
		if logPath := daemonLogPath(cfg); logPath != "" {
			_, _ = fmt.Fprintf(out, "\nTo view daemon logs: tail -f %s\n", logPath)
		}
	}
	_, _ = fmt.Fprintln(out, "To stop daemon: scanorama daemon stop")
	return nil
}

// checkForegroundOnly rejects --background and warns about daemonize: true in
// the config. The daemon no longer detaches itself; a supervisor does that.
func checkForegroundOnly(backgroundFlag, daemonize bool, warn io.Writer) error {
	if backgroundFlag {
		return errors.New("--background is no longer supported: the daemon runs in the foreground; " +
			"use systemd or another supervisor to run it in the background")
	}
	if daemonize {
		_, _ = fmt.Fprintln(warn, "Warning: daemon.daemonize is ignored; the daemon runs in the foreground")
	}
	return nil
}

// applyDaemonStartFlags lets explicitly given start flags override the config
// file, and makes the CLI's PID file the one the daemon writes.
func applyDaemonStartFlags(cmd *cobra.Command, cfg *config.Config) {
	if cmd.Flags().Changed("port") {
		cfg.API.Port = daemonPort
	}
	applyLogFileFlag(cmd, cfg)
	resolveDaemonPIDFile(cmd, cfg)
}

// applyLogFileFlag lets an explicit --log-file override logging.output. Its
// value means what it means there.
func applyLogFileFlag(cmd *cobra.Command, cfg *config.Config) {
	if f := cmd.Flag("log-file"); f != nil && f.Changed {
		cfg.Logging.Output = logging.NormalizeOutput(daemonLogFile)
	}
}

// daemonLogPath returns the file the daemon logs to: logging.output (which
// --log-file overrides) when it names a file, or "" for stdout/stderr.
func daemonLogPath(cfg *config.Config) string {
	switch out := logging.NormalizeOutput(cfg.Logging.Output); out {
	case logOutputStdout, logOutputStderr:
		return ""
	default:
		return out
	}
}

// daemonLogDesc describes where the daemon logs, for messages.
func daemonLogDesc(cfg *config.Config) string {
	return logging.NormalizeOutput(cfg.Logging.Output)
}

// setupDaemonLogging opens path for the daemon's own logger and points the
// structured (slog) logger at the same file.
func setupDaemonLogging(cfg *config.Config, path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), daemonLogDirPerm); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	//nolint:gosec // path is the operator's --log-file or logging.output
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, daemonLogFilePerm)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}

	logger, err := logging.New(logging.Config{
		Level:     logging.LogLevel(cfg.Logging.Level),
		Format:    logging.LogFormat(cfg.Logging.Format),
		Output:    path,
		AddSource: cfg.Logging.Level == "debug",
	})
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("configure logging: %w", err)
	}
	logging.SetServerDefault(logger)
	return f, nil
}

// resolveDaemonPIDFile makes the CLI and the daemon agree on one PID file:
// an explicit --pid-file wins and is written into cfg; otherwise the
// config's daemon.pid_file is used.
func resolveDaemonPIDFile(cmd *cobra.Command, cfg *config.Config) {
	if f := cmd.Flag("pid-file"); f != nil && f.Changed {
		cfg.Daemon.PIDFile = daemonPidFile
		return
	}
	daemonPidFile = cfg.Daemon.PIDFile
}

// resolvePIDFileFromConfig points stop/status at the daemon's PID file from
// the config when --pid-file was not given. Without either it returns an
// error: a guessed path would report a running daemon as stopped. The returned
// config is nil when --pid-file was given and no config could be loaded.
func resolvePIDFileFromConfig(cmd *cobra.Command) (*config.Config, error) {
	cfg, err := config.Load(getConfigFilePath())
	if err != nil {
		if f := cmd.Flag("pid-file"); f == nil || !f.Changed {
			return nil, fmt.Errorf("cannot locate the PID file, use --config or --pid-file: %w", err)
		}
		cfg = nil
	} else {
		resolveDaemonPIDFile(cmd, cfg)
	}
	if daemonPidFile == "" {
		return nil, errors.New("cannot locate the daemon: daemon.pid_file is empty, use --pid-file")
	}
	return cfg, nil
}
