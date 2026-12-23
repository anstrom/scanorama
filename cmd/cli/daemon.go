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
	"strconv"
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
	daemonStopProgressStep = 5  // show progress every N seconds
	daemonStopTimeout      = 30 // seconds to wait before force kill
	statusLineLength       = 30 // characters for status separator line

	daemonLogDirPerm  = 0o750
	daemonLogFilePerm = 0o600

	logOutputStdout = "stdout"
	logOutputStderr = "stderr"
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
	PreRunE: validateSecretKey,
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
	daemonCmd.PersistentFlags().StringVar(&daemonPidFile, "pid-file", "/tmp/scanorama.pid", "Path to PID file")

	// Flags for start command
	daemonStartCmd.Flags().StringVar(&daemonLogFile, "log-file", "", "Path to log file (default: stdout)")
	// --background is accepted so service definitions that pass
	// --background=false keep working; true is rejected in runDaemonStart.
	daemonStartCmd.Flags().BoolVar(&daemonBackground, "background", false,
		"No longer supported: the daemon runs in the foreground")
	_ = daemonStartCmd.Flags().MarkHidden("background")
	daemonStartCmd.Flags().IntVar(&daemonPort, "port", 8080, "Port for API server")

	// Add detailed descriptions
	daemonCmd.PersistentFlags().Lookup("pid-file").Usage = "File to store daemon process ID"
	daemonStartCmd.Flags().Lookup("log-file").Usage = "File to write daemon logs (empty = stdout)"
	daemonStartCmd.Flags().Lookup("port").Usage = "Port number for daemon API server"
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
	if isDaemonRunning() {
		fmt.Fprintf(os.Stderr, "Daemon is already running (PID file: %s)\n", daemonPidFile)
		fmt.Fprintf(os.Stderr, "Use 'scanorama daemon stop' to stop it first\n")
		os.Exit(1)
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

	if verbose {
		fmt.Printf("Starting daemon with configuration:\n")
		fmt.Printf("  PID file: %s\n", daemonPidFile)
		fmt.Printf("  Log file: %s\n", daemonLogDesc(cfg))
		fmt.Printf("  API port: %d\n", cfg.API.Port)
	}

	// Pass build info through to the API server so handlers can report it correctly.
	api.SetBuildInfo(version, commit, buildTime)

	// Create and start daemon
	d := daemon.New(cfg)
	if logPath := daemonLogPath(cfg); logPath != "" {
		logFile, err := setupDaemonLogging(cfg, logPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error opening log file: %v\n", err)
			os.Exit(1)
		}
		// The daemon writes to logFile until the process exits.
		d.SetLogFile(logFile)
	}
	d.SetConfigPath(getConfigFilePath())
	// Keep explicit flags in effect when SIGHUP re-reads the config file.
	d.SetConfigOverride(func(c *config.Config) { applyDaemonStartFlags(cmd, c) })

	fmt.Printf("Starting scanorama daemon...\n")
	// Start blocks until the daemon shuts down (SIGTERM/SIGINT) and has
	// cleaned up, PID file included, so there is nothing left to check here.
	err = d.Start()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error starting daemon: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Daemon stopped")
}

func runDaemonStop(cmd *cobra.Command, _ []string) {
	resolvePIDFileFromConfig(cmd)
	if !isDaemonRunning() {
		fmt.Printf("Daemon is not running (no PID file found at %s)\n", daemonPidFile)
		return
	}

	pid, err := readPIDFile()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading PID file: %v\n", err)
		os.Exit(1)
	}

	if verbose {
		fmt.Printf("Stopping daemon with PID %d...\n", pid)
	}

	// Send SIGTERM to daemon
	process, err := os.FindProcess(pid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error finding daemon process: %v\n", err)
		os.Exit(1)
	}

	err = process.Signal(syscall.SIGTERM)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error sending stop signal to daemon: %v\n", err)
		os.Exit(1)
	}

	// Wait for daemon to stop (up to configured timeout)
	fmt.Printf("Stopping daemon (PID %d)...\n", pid)
	for i := 0; i < daemonStopTimeout; i++ {
		if !isDaemonRunning() {
			fmt.Println("Daemon stopped successfully")
			return
		}
		time.Sleep(1 * time.Second)
		if i%daemonStopProgressStep == (daemonStopProgressStep - 1) {
			fmt.Printf("Waiting for daemon to stop... (%d seconds)\n", i+1)
		}
	}

	// If still running after 30 seconds, force kill
	fmt.Printf("Daemon did not stop gracefully, sending SIGKILL...\n")
	err = process.Signal(syscall.SIGKILL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error force-killing daemon: %v\n", err)
		os.Exit(1)
	}

	// Wait a bit more
	time.Sleep(2 * time.Second)
	if !isDaemonRunning() {
		fmt.Println("Daemon force-stopped")
	} else {
		fmt.Fprintf(os.Stderr, "Failed to stop daemon\n")
		os.Exit(1)
	}
}

func runDaemonStatus(cmd *cobra.Command, _ []string) {
	resolvePIDFileFromConfig(cmd)
	fmt.Printf("Scanorama Daemon Status\n")
	fmt.Println(strings.Repeat("=", statusLineLength))

	if !isDaemonRunning() {
		fmt.Printf("Status: Not running\n")
		fmt.Printf("PID file: %s (not found)\n", daemonPidFile)
		return
	}

	pid, err := readPIDFile()
	if err != nil {
		fmt.Printf("Status: Unknown (error reading PID file: %v)\n", err)
		return
	}

	// Check if process is actually running
	process, err := os.FindProcess(pid)
	if err != nil {
		fmt.Printf("Status: Not running (process not found)\n")
		fmt.Printf("PID file: %s (stale)\n", daemonPidFile)
		return
	}

	// Send signal 0 to check if process exists
	err = process.Signal(syscall.Signal(0))
	if err != nil {
		fmt.Printf("Status: Not running (process not responding)\n")
		fmt.Printf("PID file: %s (stale)\n", daemonPidFile)
		return
	}

	fmt.Printf("Status: Running\n")
	fmt.Printf("PID: %d\n", pid)
	fmt.Printf("PID file: %s\n", daemonPidFile)

	// Get additional info if available
	if info, err := os.Stat(daemonPidFile); err == nil {
		fmt.Printf("Started: %s\n", info.ModTime().Format("2006-01-02 15:04:05"))
		fmt.Printf("Uptime: %s\n", formatDuration(time.Since(info.ModTime())))
	}

	// Try to get daemon info via API (if available)
	// This would require the daemon to expose a status endpoint
	if cfg, err := config.Load(getConfigFilePath()); err == nil {
		if logPath := daemonLogPath(cfg); logPath != "" {
			fmt.Printf("\nTo view daemon logs: tail -f %s\n", logPath)
		}
	}
	fmt.Printf("To stop daemon: scanorama daemon stop\n")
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
	if f := cmd.Flag("log-file"); f != nil && f.Changed {
		cfg.Logging.Output = daemonLogFile
	}
	resolveDaemonPIDFile(cmd, cfg)
}

// daemonLogPath returns the file the daemon logs to: logging.output (which
// --log-file overrides) when it names a file, or "" for stdout/stderr.
func daemonLogPath(cfg *config.Config) string {
	switch out := strings.TrimSpace(cfg.Logging.Output); out {
	case "", logOutputStdout, logOutputStderr:
		return ""
	default:
		return out
	}
}

// daemonLogDesc describes where the daemon logs, for messages.
func daemonLogDesc(cfg *config.Config) string {
	if p := daemonLogPath(cfg); p != "" {
		return p
	}
	return logOutputStdout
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
	logging.SetDefault(logger)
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
	if cfg.Daemon.PIDFile != "" {
		daemonPidFile = cfg.Daemon.PIDFile
	}
}

// resolvePIDFileFromConfig points stop/status at the daemon's PID file from
// the config when --pid-file was not given. Without a loadable config the
// --pid-file default stays.
func resolvePIDFileFromConfig(cmd *cobra.Command) {
	cfg, err := config.Load(getConfigFilePath())
	if err != nil {
		return
	}
	resolveDaemonPIDFile(cmd, cfg)
}

func isDaemonRunning() bool {
	if _, err := os.Stat(daemonPidFile); os.IsNotExist(err) {
		return false
	}

	pid, err := readPIDFile()
	if err != nil {
		return false
	}

	// Check if process exists
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	// Send signal 0 to check if process is alive
	err = process.Signal(syscall.Signal(0))
	return err == nil
}

func readPIDFile() (int, error) {
	// #nosec G304 - daemonPidFile is a controlled path from command line flags
	data, err := os.ReadFile(daemonPidFile)
	if err != nil {
		return 0, err
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("invalid PID in file: %v", err)
	}

	return pid, nil
}
