// Package daemon provides the background service functionality for scanorama.
// It manages scheduled discovery and scanning jobs, handles API endpoints,
// and coordinates the overall operation of the scanning system.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

const (
	// Health check interval in seconds.
	healthCheckIntervalSeconds = 10

	// daemonChildEnv marks the process fork re-executes, so it runs instead
	// of forking again.
	daemonChildEnv = "SCANORAMA_DAEMON_CHILD"

	// signalBufferSize is how many signals may queue before the handler
	// goroutine picks them up.
	signalBufferSize = 8

	// defaultReconnectBaseDelay is the first backoff step of reconnectDatabase.
	defaultReconnectBaseDelay = 2 * time.Second

	// childStartupWindow is how long the launching process watches a forked
	// daemon before reporting success: a child that exits within it (bad
	// config, unreachable database, port in use) fails the start instead.
	childStartupWindow = 3 * time.Second
)

// File permission constants.
const (
	DefaultDirPermissions  = 0o750
	DefaultFilePermissions = 0o600
)

// errDaemonStopped is returned when a resource would be published after
// cleanup has already run, e.g. Stop timed out while Start was initializing.
var errDaemonStopped = errors.New("daemon stopped")

// connectFunc opens and migrates the database; a field so tests can stub it.
type connectFunc func(ctx context.Context, cfg *db.Config) (*db.DB, error)

// Daemon represents the main daemon process.
type Daemon struct {
	pidFile string
	logger  *log.Logger
	// logFile, when set, receives the daemon's log and a forked child's
	// stdout and stderr; nil means stdout, and a detached child's output is
	// discarded.
	logFile *os.File
	// startupWindow is how long fork watches the child; see childStartupWindow.
	startupWindow time.Duration
	ctx           context.Context
	cancel        context.CancelFunc
	connect       connectFunc
	// reconnectBaseDelay is the first backoff step of reconnectDatabase.
	reconnectBaseDelay time.Duration
	// configPath is the file SIGHUP reloads; empty disables reload.
	configPath string

	// configOverride re-applies command-line overrides to a reloaded config.
	configOverride func(*config.Config)

	done      chan struct{}
	doneOnce  sync.Once
	cleanOnce sync.Once
	// apiWG tracks goroutines running apiServer.Start and SIGHUP reloads;
	// cleanup waits on it so the server has drained before the database is
	// closed.
	apiWG sync.WaitGroup
	// reloadMu serializes SIGHUP reloads with each other and with run's
	// initial API server launch, so at most one server is ever live.
	reloadMu sync.Mutex
	// ready is set once Start has initialized the database and API server;
	// SIGHUPs before that are ignored rather than racing initialization.
	ready atomic.Bool

	// mu guards the fields below. Start writes database and apiServer, and
	// SIGHUP replaces config, while Stop, the signal goroutine and the run
	// loop may read them.
	mu        sync.RWMutex
	config    *config.Config
	database  *db.DB
	apiServer *api.Server
	apiRun    *apiRun // the launched apiServer, nil until run starts it
	closed    bool    // set by cleanup; later publishes are refused
	debugMode bool
}

// absPath resolves a relative path against the current directory, before
// Start changes to the work directory; the CLI resolves the same config
// string from the same directory, so both agree on the PID file.
func absPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// New creates a new daemon instance.
func New(cfg *config.Config) *Daemon {
	ctx, cancel := context.WithCancel(context.Background())

	return &Daemon{
		config:  cfg,
		pidFile: absPath(cfg.Daemon.PIDFile),
		logger:  log.New(os.Stdout, "[daemon] ", log.LstdFlags|log.Lshortfile),
		ctx:     ctx,
		cancel:  cancel,
		connect: db.ConnectAndMigrate,

		reconnectBaseDelay: defaultReconnectBaseDelay,
		startupWindow:      childStartupWindow,
		done:               make(chan struct{}),
	}
}

// SetLogFile sends the daemon's log to f. With --background, the forked
// child also gets f as stdout and stderr, so its output, panics included,
// is kept. Call it before Start.
func (d *Daemon) SetLogFile(f *os.File) {
	d.logFile = f
	if f != nil {
		d.logger.SetOutput(f)
	}
}

// SetConfigPath records the file the configuration was loaded from, so a
// SIGHUP reload re-reads that file. Call it before Start: a relative path is
// resolved now, because Start may change to the configured work directory.
func (d *Daemon) SetConfigPath(path string) {
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	d.configPath = path
}

// SetConfigOverride registers fn to adjust every configuration SIGHUP
// reloads, so command-line overrides (e.g. --port) survive a reload. Call it
// before Start.
func (d *Daemon) SetConfigOverride(fn func(*config.Config)) {
	d.configOverride = fn
}

// markDone closes d.done exactly once, releasing a Stop that waits on it.
func (d *Daemon) markDone() {
	d.doneOnce.Do(func() { close(d.done) })
}

// getConfig returns the current configuration.
func (d *Daemon) getConfig() *config.Config {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.config
}

// setConfig replaces the configuration (SIGHUP reload).
func (d *Daemon) setConfig(cfg *config.Config) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.config = cfg
}

// getDatabase returns the current database connection, or nil.
func (d *Daemon) getDatabase() *db.DB {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.database
}

// getAPIServer returns the current API server, or nil.
func (d *Daemon) getAPIServer() *api.Server {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.apiServer
}

// setDatabase publishes database. If cleanup has already run it closes
// database instead, so a connection opened after Stop gave up is not leaked.
func (d *Daemon) setDatabase(database *db.DB) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		if err := database.Close(); err != nil {
			d.logger.Printf("Error closing database opened after shutdown: %v", err)
		}
		return errDaemonStopped
	}
	d.database = database
	d.mu.Unlock()
	return nil
}

// apiRun is one launched API server: cancel ends its Start whatever state it
// is in, and done closes once Start has returned.
type apiRun struct {
	srv    *api.Server
	cancel context.CancelFunc
	done   chan struct{}
}

// goTracked runs fn on a goroutine tracked by apiWG unless cleanup has run or
// shutdown began. apiWG.Add happens under d.mu while not closed, so it never
// races cleanup's apiWG.Wait.
func (d *Daemon) goTracked(fn func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.ctx.Err() != nil {
		return false
	}
	d.apiWG.Add(1)
	go func() {
		defer d.apiWG.Done()
		fn()
	}()
	return true
}

// launchAPIServer publishes srv and runs it on a tracked goroutine under its
// own context, unless cleanup has run or shutdown began.
func (d *Daemon) launchAPIServer(srv *api.Server) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.ctx.Err() != nil {
		return errDaemonStopped
	}
	runCtx, cancel := context.WithCancel(d.ctx)
	run := &apiRun{srv: srv, cancel: cancel, done: make(chan struct{})}
	d.apiServer = srv
	d.apiRun = run
	d.apiWG.Add(1)
	go func() {
		defer d.apiWG.Done()
		defer close(run.done)
		defer cancel()
		// srv's own address: on a SIGHUP restart d.config is still the old one.
		d.logger.Printf("Starting API server on %s", srv.GetAddress())
		// ErrServerClosed is the normal result of a restart or shutdown.
		if err := srv.Start(runCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.logger.Printf("API server error: %v", err)
		}
	}()
	return nil
}

// stopAPIRun stops a launched server and waits until its Start has returned.
// Stop alone is not enough: it is a no-op until Start has marked the server
// running, whereas a cancelled context makes Start shut down whenever it
// gets there.
func (d *Daemon) stopAPIRun(run *apiRun) {
	run.cancel()
	if err := run.srv.Stop(); err != nil {
		d.logger.Printf("Failed to stop API server: %v", err)
	}
	<-run.done
}

// setAPIServer publishes apiServer unless cleanup has already run.
func (d *Daemon) setAPIServer(apiServer *api.Server) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errDaemonStopped
	}
	d.apiServer = apiServer
	return nil
}

// Start starts the daemon. It blocks until the daemon shuts down and has
// cleaned up. Whatever path it returns by, it closes d.done so a concurrent
// Stop does not wait for the full shutdown timeout.
func (d *Daemon) Start() error {
	defer d.markDone()
	d.logger.Println("Starting scanorama daemon...")
	cfg := d.getConfig()

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("configuration validation failed: %w", err)
	}

	// Fork to background if daemon mode is enabled. This comes before the
	// change to the working directory: the child re-runs the original command
	// line from the original directory, so relative paths such as --config
	// resolve the same way, and then changes directory itself.
	if cfg.Daemon.Daemonize {
		if err := d.fork(); err != nil {
			return fmt.Errorf("failed to fork daemon: %w", err)
		}
	}

	// Create working directory if needed
	if cfg.Daemon.WorkDir != "" {
		if err := os.MkdirAll(cfg.Daemon.WorkDir, DefaultDirPermissions); err != nil {
			return fmt.Errorf("failed to create working directory: %w", err)
		}
		if err := os.Chdir(cfg.Daemon.WorkDir); err != nil {
			return fmt.Errorf("failed to change to working directory: %w", err)
		}
	}

	// Drop privileges if configured
	if err := d.dropPrivileges(); err != nil {
		return fmt.Errorf("failed to drop privileges: %w", err)
	}

	// Create PID file
	if err := d.createPIDFile(); err != nil {
		return fmt.Errorf("failed to create PID file: %w", err)
	}

	// Setup signal handling
	d.setupSignalHandlers()

	// Initialize database connection
	if err := d.initDatabase(); err != nil {
		d.cleanup()
		return fmt.Errorf("failed to initialize database: %w", err)
	}

	// Initialize API server if enabled
	if err := d.initAPIServer(); err != nil {
		d.cleanup()
		return fmt.Errorf("failed to initialize API server: %w", err)
	}

	// Start the main daemon loop. It returns once the context is cancelled —
	// by SIGTERM/SIGINT or Stop — and Start then releases everything itself,
	// since a signal-driven shutdown has no Stop caller to do it.
	d.logger.Println("Daemon started successfully")
	d.ready.Store(true)
	err := d.run()
	d.cleanup()
	return err
}

// Stop stops the daemon gracefully: it cancels the context and waits up to
// ShutdownTimeout for Start to finish its own cleanup, then runs cleanup
// itself. That call blocks until any cleanup already in progress (e.g. an API
// server still draining) completes. It is safe to call while Start is still
// initializing: Start then returns early and closes d.done.
func (d *Daemon) Stop() error {
	d.logger.Println("Stopping daemon...")

	// Cancel context to signal shutdown
	d.cancel()

	// Wait for graceful shutdown with timeout
	select {
	case <-d.done:
		d.logger.Println("Daemon stopped gracefully")
	case <-time.After(d.getConfig().Daemon.ShutdownTimeout):
		d.logger.Println("Shutdown timeout reached, forcing exit")
	}

	d.cleanup()
	return nil
}

// fork creates a background process.
func (d *Daemon) fork() error {
	// The re-executed child carries daemonChildEnv and must not fork again.
	// (A ppid == 1 check is not enough: under a subreaper such as a systemd
	// user session or tmux the child's parent is not PID 1.)
	if os.Getenv(daemonChildEnv) == "1" || os.Getppid() == 1 {
		return nil // Already a daemon
	}

	// Fork the process
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	// Prepare arguments (exclude daemon flag to prevent infinite forking)
	args := []string{executable}
	for _, arg := range os.Args[1:] {
		if arg != "--daemon" && arg != "-d" {
			args = append(args, arg)
		}
	}

	// Create process attributes
	// The child inherits the current directory (see Start) and gets its own
	// session, so the terminal's Ctrl-C or hangup no longer reaches it.
	procAttr := childProcAttr(d.logFile)

	// Start the child process
	//nolint:gosec // G702: executable comes from os.Executable(), not user input
	process, err := os.StartProcess(executable, args, procAttr)
	if err != nil {
		return fmt.Errorf("failed to start daemon process: %w", err)
	}

	d.logger.Printf("Daemon forked with PID %d", process.Pid)

	// Startup failures after this point happen in the detached child, so
	// watch it briefly rather than reporting success unseen.
	if err := waitForChildStartup(process.Wait, d.startupWindow); err != nil {
		return withLogHint(err, d.logFile)
	}

	// Exit parent process
	os.Exit(0)
	return nil
}

// childProcAttr describes the re-executed daemon: detached from the
// terminal in its own session, marked with daemonChildEnv, and with stdout
// and stderr on logFile when there is one (a nil entry closes the fd).
func childProcAttr(logFile *os.File) *os.ProcAttr {
	return &os.ProcAttr{
		Env:   append(os.Environ(), daemonChildEnv+"=1"),
		Files: []*os.File{nil, logFile, logFile},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	}
}

// withLogHint tells the user where a failed background start left its
// output, or how to keep it next time.
func withLogHint(err error, logFile *os.File) error {
	if logFile != nil {
		return fmt.Errorf("%w; see %s", err, logFile.Name())
	}
	return fmt.Errorf("%w; start with --log-file to keep its output", err)
}

// waitForChildStartup waits up to window for a forked daemon to exit. An
// exit within the window means the daemon failed to start; a child still
// running when the window ends is taken as started.
func waitForChildStartup(wait func() (*os.ProcessState, error), window time.Duration) error {
	exited := make(chan string, 1)
	go func() {
		state, err := wait()
		switch {
		case err != nil:
			exited <- err.Error()
		case state != nil:
			exited <- state.String()
		default:
			exited <- "unknown status"
		}
	}()

	select {
	case status := <-exited:
		return fmt.Errorf("daemon exited during startup (%s)", status)
	case <-time.After(window):
		return nil
	}
}

// dropPrivileges drops root privileges if configured.
func (d *Daemon) dropPrivileges() error {
	cfg := d.getConfig()
	return DropPrivileges(cfg.Daemon.User, cfg.Daemon.Group, d.logger.Printf)
}

// DropPrivileges drops root privileges to the given user and group when the
// process is running as root and both names are non-empty. It is safe to call
// when not root — it logs a notice and returns nil. The logf argument accepts
// a printf-style function so callers can plug in any logger.
//
// Order matters: group must be changed before user because setuid discards
// the ability to call setgid afterwards.
//
// WARNING: once privileges are dropped the process cannot reclaim them. Callers
// that need to invoke nmap with raw-socket access (SYN/OS-detection scans)
// must do so before calling this function.
func DropPrivileges(userName, groupName string, logf func(string, ...any)) error {
	if userName == "" && groupName == "" {
		return nil // nothing to do
	}

	if os.Getuid() != 0 {
		if logf != nil {
			logf("not running as root — skipping privilege drop (requested user=%q group=%q)", userName, groupName)
		}
		return nil
	}

	// Drop group first.
	if groupName != "" {
		grp, err := user.LookupGroup(groupName)
		if err != nil {
			return fmt.Errorf("lookup group %q: %w", groupName, err)
		}
		gid, err := strconv.Atoi(grp.Gid)
		if err != nil {
			return fmt.Errorf("invalid GID for group %q: %w", groupName, err)
		}
		if err := syscall.Setgid(gid); err != nil {
			return fmt.Errorf("setgid(%d) for group %q: %w", gid, groupName, err)
		}
		if logf != nil {
			logf("dropped to group %s (GID %d)", groupName, gid)
		}
	}

	// Drop user.
	if userName != "" {
		usr, err := user.Lookup(userName)
		if err != nil {
			return fmt.Errorf("lookup user %q: %w", userName, err)
		}
		uid, err := strconv.Atoi(usr.Uid)
		if err != nil {
			return fmt.Errorf("invalid UID for user %q: %w", userName, err)
		}
		if err := syscall.Setuid(uid); err != nil {
			return fmt.Errorf("setuid(%d) for user %q: %w", uid, userName, err)
		}
		if logf != nil {
			logf("dropped to user %s (UID %d)", userName, uid)
		}
	}

	return nil
}

// createPIDFile creates the PID file.
func (d *Daemon) createPIDFile() error {
	if d.pidFile == "" {
		return nil // No PID file configured
	}

	// Ensure directory exists
	dir := filepath.Dir(d.pidFile)
	if err := os.MkdirAll(dir, DefaultDirPermissions); err != nil {
		return fmt.Errorf("failed to create PID file directory: %w", err)
	}

	// Check if PID file already exists
	if err := d.checkExistingPID(); err != nil {
		return err
	}

	// Write current PID under d.mu so it cannot land after cleanup removed
	// the file: cleanup marks the daemon closed before removing it.
	pid := os.Getpid()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errDaemonStopped
	}
	if err := os.WriteFile(d.pidFile, []byte(strconv.Itoa(pid)), DefaultFilePermissions); err != nil {
		return fmt.Errorf("failed to write PID file: %w", err)
	}

	d.logger.Printf("Created PID file: %s (PID: %d)", d.pidFile, pid)
	return nil
}

// setupSignalHandlers sets up signal handling for graceful shutdown.
func (d *Daemon) setupSignalHandlers() {
	// signal.Notify drops a signal when the channel is full, so leave room
	// for a burst (e.g. SIGHUP immediately followed by SIGTERM).
	sigChan := make(chan os.Signal, signalBufferSize)

	// Register signal handlers
	signal.Notify(sigChan,
		syscall.SIGTERM, // Termination signal
		syscall.SIGINT,  // Interrupt signal (Ctrl+C)
		syscall.SIGHUP,  // Hangup signal (reload config)
		syscall.SIGUSR1, // User signal 1 (custom action)
		syscall.SIGUSR2, // User signal 2 (custom action)
	)

	go func() {
		for sig := range sigChan {
			d.logger.Printf("Received signal: %v", sig)

			switch sig {
			case syscall.SIGTERM, syscall.SIGINT:
				d.logger.Println("Initiating graceful shutdown...")
				d.cancel()
				return
			case syscall.SIGHUP:
				if !d.ready.Load() {
					d.logger.Println("Received SIGHUP during startup - configuration reload skipped")
					continue
				}
				d.logger.Println("Received SIGHUP - reloading configuration...")
				// Off the signal goroutine: restarting the API server drains
				// its scans, and SIGTERM must stay deliverable meanwhile.
				if !d.goTracked(d.reloadAndLog) {
					d.logger.Println("Shutting down, configuration reload skipped")
				}
			case syscall.SIGUSR1:
				d.logger.Println("Received SIGUSR1 - dumping status...")
				d.dumpStatus()
			case syscall.SIGUSR2:
				d.logger.Println("Received SIGUSR2 - toggling debug mode...")
				d.toggleDebugMode()
			}
		}
	}()
}

// initDatabase initializes the database connection.
func (d *Daemon) initDatabase() error {
	d.logger.Println("Connecting to database...")

	// Connect to database with migration
	dbConfig := d.getConfig().GetDatabaseConfig()
	database, err := d.connect(d.ctx, &dbConfig)
	if err != nil {
		return fmt.Errorf("database connection failed: %w", err)
	}

	if err := d.setDatabase(database); err != nil {
		return err
	}
	d.logger.Println("Database connection established")
	return nil
}

// initAPIServer initializes the API server.
func (d *Daemon) initAPIServer() error {
	cfg := d.getConfig()
	if !cfg.IsAPIEnabled() {
		d.logger.Println("API server disabled, skipping initialization")
		return nil
	}

	// api.New touches the database (stale-job recovery); skip it if shutdown
	// has begun and cleanup may already have closed the connection.
	if err := d.ctx.Err(); err != nil {
		return fmt.Errorf("API server not created: %w", err)
	}

	d.logger.Printf("Initializing API server on %s", cfg.GetAPIAddress())

	// Create API server
	apiServer, err := api.New(cfg, d.getDatabase())
	if err != nil {
		return fmt.Errorf("API server creation failed: %w", err)
	}

	// Bind now, as startAPIServerWith does on reload: a port that is in use
	// fails Start instead of leaving a daemon running without its API.
	if err := apiServer.Listen(); err != nil {
		_ = apiServer.Stop()
		return fmt.Errorf("API server failed to bind: %w", err)
	}

	if err := d.setAPIServer(apiServer); err != nil {
		_ = apiServer.Stop() // releases the bound listener
		return err
	}
	d.logger.Println("API server initialized")
	return nil
}

// checkExistingPID checks if a PID file exists and if the process is still running.
func (d *Daemon) checkExistingPID() error {
	if _, err := os.Stat(d.pidFile); os.IsNotExist(err) {
		return nil // No PID file exists
	}

	// Read existing PID
	data, err := os.ReadFile(d.pidFile)
	if err != nil {
		return fmt.Errorf("failed to read existing PID file: %w", err)
	}

	pid, err := strconv.Atoi(string(data))
	if err != nil {
		// Invalid PID file, remove it
		_ = os.Remove(d.pidFile)
		return nil
	}

	// Check if process is still running
	if d.isProcessRunning(pid) {
		return fmt.Errorf("daemon already running with PID %d", pid)
	}

	// Remove stale PID file
	_ = os.Remove(d.pidFile)
	return nil
}

// isProcessRunning checks if a process with the given PID is running.
func (d *Daemon) isProcessRunning(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	err = process.Signal(syscall.Signal(0))
	return err == nil
}

// run executes the main daemon loop.
func (d *Daemon) run() error {
	d.logger.Println("Entering main daemon loop...")

	d.launchInitialAPIServer()

	// Main daemon loop
	for {
		select {
		case <-d.ctx.Done():
			d.logger.Println("Shutdown signal received")
			return nil

		case <-time.After(healthCheckIntervalSeconds * time.Second):
			// Periodic health check or maintenance task
			d.performHealthCheck()
		}
	}
}

// launchInitialAPIServer starts the server initAPIServer created, unless a
// SIGHUP during startup already replaced (or removed) it.
func (d *Daemon) launchInitialAPIServer() {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	d.mu.RLock()
	srv, launched := d.apiServer, d.apiRun != nil
	d.mu.RUnlock()
	if srv == nil || launched {
		return
	}
	if err := d.launchAPIServer(srv); err != nil {
		d.logger.Printf("API server not started: %v", err)
	}
}

// performHealthCheck performs periodic health checks.
func (d *Daemon) performHealthCheck() {
	// Check database connection
	if database := d.getDatabase(); database != nil {
		if err := database.Ping(d.ctx); err != nil {
			d.logger.Printf("Database health check failed: %v", err)
			if err := d.reconnectDatabase(); err != nil {
				d.logger.Printf("Database reconnection failed: %v", err)
			}
		}
	}

	// Additional health checks can be added here:
	// - Check scanning workers status
	// - Check API server status
	// - Monitor resource usage
}

// cleanup performs cleanup tasks. It runs at most once: Start's error path
// and Stop may both call it, possibly concurrently.
func (d *Daemon) cleanup() {
	d.cleanOnce.Do(d.doCleanup)
}

func (d *Daemon) doCleanup() {
	d.logger.Println("Performing cleanup...")

	// Stop the run loop and tell API server goroutines to shut down.
	d.cancel()

	// Snapshot the resources and refuse later publishes, so anything Start
	// opens from here on is closed by Start itself.
	d.mu.Lock()
	d.closed = true
	apiServer, database := d.apiServer, d.database
	d.mu.Unlock()

	// Stop API server
	if apiServer != nil {
		d.logger.Println("Stopping API server...")
		if err := apiServer.Stop(); err != nil {
			d.logger.Printf("Error stopping API server: %v", err)
		} else {
			d.logger.Println("API server stopped")
		}
	}

	// Wait for API server goroutines to finish draining requests and scans
	// before the database they use is closed.
	d.apiWG.Wait()

	// Close database connection
	if database != nil {
		if err := database.Close(); err != nil {
			d.logger.Printf("Error closing database: %v", err)
		}
	}

	// Remove PID file
	if d.pidFile != "" {
		if err := os.Remove(d.pidFile); err != nil {
			d.logger.Printf("Error removing PID file: %v", err)
		} else {
			d.logger.Printf("Removed PID file: %s", d.pidFile)
		}
	}

	d.logger.Println("Cleanup completed")
}

// reloadAndLog runs reloadConfiguration and logs the outcome (SIGHUP).
func (d *Daemon) reloadAndLog() {
	if err := d.reloadConfiguration(); err != nil {
		d.logger.Printf("Configuration reload failed: %v", err)
		return
	}
	d.logger.Println("Configuration reloaded successfully")
}

// reloadConfiguration reloads the daemon configuration from file. Reloads
// are serialized, so overlapping SIGHUPs apply one after the other.
func (d *Daemon) reloadConfiguration() error {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	d.logger.Println("Starting configuration reload...")

	if d.configPath == "" {
		return errors.New("no configuration file to reload")
	}

	// Load new configuration from file
	newConfig, err := config.Load(d.configPath)
	if err != nil {
		return fmt.Errorf("failed to load new configuration: %w", err)
	}
	if d.configOverride != nil {
		d.configOverride(newConfig)
	}

	// Validate the new configuration
	if err := newConfig.Validate(); err != nil {
		return fmt.Errorf("new configuration is invalid: %w", err)
	}

	// Restart the API server if its settings changed. On failure it is back
	// on the previous settings, so keep the previous configuration too.
	if d.hasAPIConfigChanged(d.getConfig(), newConfig) {
		if err := d.restartAPIServer(newConfig); err != nil {
			return fmt.Errorf("API server restart failed, previous configuration kept: %w", err)
		}
	}

	// Update configuration
	d.setConfig(newConfig)
	d.logger.Println("Configuration reload completed successfully")
	return nil
}

// dumpStatus dumps the current daemon status to the log.
func (d *Daemon) dumpStatus() {
	d.mu.RLock()
	debugMode := d.debugMode
	d.mu.RUnlock()

	cfg := d.getConfig()
	d.logger.Println("=== DAEMON STATUS DUMP ===")
	d.logger.Printf("PID: %d", os.Getpid())
	d.logger.Printf("Debug Mode: %t", debugMode)

	// Memory statistics
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	d.logger.Printf("Memory Usage: Alloc=%d KB, TotalAlloc=%d KB, Sys=%d KB, NumGC=%d",
		m.Alloc/1024, m.TotalAlloc/1024, m.Sys/1024, m.NumGC)
	d.logger.Printf("Goroutines: %d", runtime.NumGoroutine())

	// Database status
	if database := d.getDatabase(); database != nil {
		if err := database.Ping(d.ctx); err != nil {
			d.logger.Printf("Database Status: DISCONNECTED (%v)", err)
		} else {
			d.logger.Println("Database Status: CONNECTED")
		}
	} else {
		d.logger.Println("Database Status: NOT CONFIGURED")
	}

	// API server status
	if d.getAPIServer() != nil && cfg.API.Enabled {
		d.logger.Printf("API Server: RUNNING on %s:%d", cfg.API.Host, cfg.API.Port)
	} else {
		d.logger.Println("API Server: DISABLED")
	}

	d.logger.Printf("Working Directory: %s", cfg.Daemon.WorkDir)
	d.logger.Println("=== END STATUS DUMP ===")
}

// toggleDebugMode toggles debug mode on/off.
func (d *Daemon) toggleDebugMode() {
	d.mu.Lock()
	d.debugMode = !d.debugMode
	newMode := d.debugMode
	d.mu.Unlock()

	if newMode {
		d.logger.Println("Debug mode ENABLED")
		d.logger.Println("- Verbose logging activated")
		d.logger.Println("- Performance metrics collection enabled")
	} else {
		d.logger.Println("Debug mode DISABLED")
		d.logger.Println("- Logging returned to normal level")
		d.logger.Println("- Performance metrics collection disabled")
	}
}

// reconnectDatabase waits for the database to become reachable again, with
// exponential backoff. With an existing connection pool it only re-pings it:
// database/sql re-dials on its own, and the API server holds that same *db.DB,
// so replacing it would leave every handler on a closed pool. Only when there
// is no pool yet does it open (and migrate) a new one.
func (d *Daemon) reconnectDatabase() error {
	const maxRetries = 5
	const maxDelay = 30 * time.Second
	baseDelay := d.reconnectBaseDelay

	d.logger.Println("Attempting database reconnection...")

	for attempt := 1; attempt <= maxRetries; attempt++ {
		// Calculate delay with exponential backoff
		multiplier := int64(1) << (attempt - 1)
		delay := time.Duration(int64(baseDelay) * multiplier)
		if delay > maxDelay {
			delay = maxDelay
		}

		d.logger.Printf("Reconnection attempt %d/%d", attempt, maxRetries)

		// Wait before attempting (except for first attempt)
		if attempt > 1 {
			select {
			case <-d.ctx.Done():
				return fmt.Errorf("reconnection cancelled due to shutdown")
			case <-time.After(delay):
				// Continue with reconnection attempt
			}
		}

		if existing := d.getDatabase(); existing != nil {
			err := existing.Ping(d.ctx)
			if err == nil {
				d.logger.Println("Database reachable again")
				return nil
			}
			d.logger.Printf("Reconnection attempt %d failed: %v", attempt, err)
			if attempt == maxRetries {
				return fmt.Errorf("database unreachable after %d attempts: %w", maxRetries, err)
			}
			continue
		}

		// No pool yet: open one
		dbConfig := d.getConfig().GetDatabaseConfig()
		database, err := d.connect(d.ctx, &dbConfig)
		if err != nil {
			d.logger.Printf("Reconnection attempt %d failed: %v", attempt, err)
			if attempt == maxRetries {
				return fmt.Errorf("failed to reconnect after %d attempts: %w", maxRetries, err)
			}
			continue
		}

		// Success - update database reference
		if err := d.setDatabase(database); err != nil {
			return err
		}
		d.logger.Println("Database reconnection successful")
		return nil
	}

	return fmt.Errorf("all reconnection attempts failed")
}

// hasAPIConfigChanged checks if API configuration has changed.
func (d *Daemon) hasAPIConfigChanged(oldConfig, newConfig *config.Config) bool {
	return oldConfig.API.Enabled != newConfig.API.Enabled ||
		oldConfig.API.Host != newConfig.API.Host ||
		oldConfig.API.Port != newConfig.API.Port
}

// restartAPIServer replaces the running API server with one built from
// newConfig. If the new server cannot be created or cannot bind its address,
// a server on the current (previous) settings is brought back and the error
// is returned, so the caller can keep the previous configuration.
func (d *Daemon) restartAPIServer(newConfig *config.Config) error {
	d.logger.Println("API configuration changed, restarting API server...")
	prevConfig := d.getConfig()

	// Stop the existing API server and wait until it is fully gone, so its
	// port is free and its scheduler can no longer fire.
	d.mu.Lock()
	oldRun, oldSrv := d.apiRun, d.apiServer
	d.apiRun, d.apiServer = nil, nil
	d.mu.Unlock()
	if oldRun != nil {
		d.stopAPIRun(oldRun)
	} else if oldSrv != nil {
		_ = oldSrv.Stop() // created but never launched (SIGHUP during startup)
	}

	// Start new API server if enabled
	if !newConfig.API.Enabled {
		return nil
	}

	err := d.startAPIServerWith(newConfig)
	if err == nil {
		return nil
	}
	if errors.Is(err, errDaemonStopped) {
		return err // shutting down: nothing to bring back
	}
	if oldRun == nil && oldSrv == nil {
		return err // there was no server to bring back
	}
	if rbErr := d.startAPIServerWith(prevConfig); rbErr != nil {
		return fmt.Errorf("%w; restoring the previous API server also failed: %w", err, rbErr)
	}
	d.logger.Printf("Restored API server on previous settings (%s)", prevConfig.GetAPIAddress())
	return err
}

// startAPIServerWith creates an API server from cfg, binds its address and
// launches it. Binding first turns a port conflict into an error here rather
// than a log line from a server that is already published.
func (d *Daemon) startAPIServerWith(cfg *config.Config) error {
	srv, err := api.New(cfg, d.getDatabase())
	if err != nil {
		return fmt.Errorf("create API server: %w", err)
	}
	if err := srv.Listen(); err != nil {
		_ = srv.Stop()
		return err
	}
	if err := d.launchAPIServer(srv); err != nil {
		_ = srv.Stop() // releases the bound listener
		return err
	}
	return nil
}
