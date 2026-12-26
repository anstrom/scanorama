// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file implements the API server command for running a standalone API server
// without the full daemon functionality.
package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/daemon"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

// The range of TCP ports a server can be told to listen on.
const (
	minTCPPort = 1
	maxTCPPort = 65535
)

var (
	apiHost string
	apiPort int
)

// apiCmd represents the api command.
var apiCmd = &cobra.Command{
	Use:   "api",
	Short: "Run scanorama API server",
	Long: `Run the scanorama API server, scan queue and scheduler in the foreground.

It serves the same endpoints and runs the same jobs as 'scanorama daemon
start', without the daemon's PID file, SIGHUP reload and database health
checks.

The API server provides:
  - REST endpoints for CRUD operations
  - Real-time WebSocket connections for scan updates
  - Prometheus metrics endpoint
  - Health check and status endpoints`,
	Example: `  scanorama api
  scanorama api --host 0.0.0.0 --port 8080
  scanorama api --config /etc/scanorama/config.yaml`,
	PreRunE: prepareServerCommand,
	RunE:    runAPIServer,
}

// prepareServerCommand runs before both server commands. It applies the logging
// settings to every structured message, and validates --port and the key before
// the command connects to the database.
func prepareServerCommand(cmd *cobra.Command, args []string) error {
	logging.SetServerDefault(logging.Default())
	if err := validatePortFlag(cmd); err != nil {
		return err
	}
	return validateSecretKey(cmd, args)
}

// validatePortFlag refuses a --port that was given and names no TCP port.
func validatePortFlag(cmd *cobra.Command) error {
	if !cmd.Flags().Changed("port") {
		return nil
	}
	port, err := cmd.Flags().GetInt("port")
	if err != nil {
		return fmt.Errorf("reading --port: %w", err)
	}
	if port < minTCPPort || port > maxTCPPort {
		return fmt.Errorf("--port must be between %d and %d, got %d", minTCPPort, maxTCPPort, port)
	}
	return nil
}

func validateSecretKey(_ *cobra.Command, _ []string) error {
	return appcrypto.ValidateKey()
}

func init() {
	rootCmd.AddCommand(apiCmd)

	// API-specific flags
	apiCmd.Flags().StringVar(&apiHost, "host", "", "API server host address (overrides config)")
	apiCmd.Flags().IntVar(&apiPort, "port", 0, "API server port (overrides config)")

	// Add detailed descriptions
	apiCmd.Flags().Lookup("host").Usage = "Host address to bind API server (default: api.host from the config)"
	apiCmd.Flags().Lookup("port").Usage = "Port number for API server, 1-65535 (default: api.port from the config)"
}

// loadAndValidateConfig loads and validates the API configuration, with the
// flags cmd was given applied over it.
func loadAndValidateConfig(cmd *cobra.Command) (*config.Config, error) {
	cfg, err := config.Load(getConfigFilePath())
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}

	// Override API configuration from command line flags
	if cmd.Flags().Changed("host") {
		cfg.API.Host = apiHost
	}
	if cmd.Flags().Changed("port") {
		cfg.API.Port = apiPort
	}

	// Validate that API is enabled
	if !cfg.API.Enabled {
		return nil, fmt.Errorf("API server is disabled in configuration\n" +
			"Enable it by setting 'api.enabled: true' in config")
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("configuration validation failed: %w", err)
	}

	return cfg, nil
}

// setupDatabase initializes and tests the database connection.
func setupDatabase(cfg *config.Config, logger *slog.Logger) (*db.DB, error) {
	logger.Info("Connecting to database...")
	database, err := db.ConnectAndMigrate(context.Background(), &cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("database connection failed: %w", err)
	}

	// Test database connection
	if err := database.Ping(context.Background()); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("database ping failed: %w", err)
	}

	logger.Info("Database connection established")
	return database, nil
}

// printStartupInfo prints verbose startup information.
func printStartupInfo(cfg *config.Config) {
	if verbose {
		fmt.Printf("API server configuration:\n")
		fmt.Printf("  Address: %s\n", cfg.GetAPIAddress())
		fmt.Printf("  TLS enabled: %t\n", cfg.API.TLS.Enabled)
		fmt.Printf("  Auth enabled: %t\n", cfg.API.AuthEnabled)
		fmt.Printf("  CORS enabled: %t\n", cfg.API.EnableCORS)
		fmt.Printf("  Rate limiting: %t\n", cfg.API.RateLimitEnabled)
		if cfg.API.AuthEnabled {
			fmt.Printf("  API keys configured: %d\n", len(cfg.API.APIKeys))
		}
	}
}

// printAPIEndpoints prints available API endpoints.
func printAPIEndpoints() {
	if verbose {
		fmt.Printf("Available endpoints:\n")
		fmt.Printf("  GET  /api/v1/liveness     - Liveness check\n")
		fmt.Printf("  GET  /api/v1/health       - Health check\n")
		fmt.Printf("  GET  /api/v1/status       - System status\n")
		fmt.Printf("  GET  /api/v1/scans        - List scans\n")
		fmt.Printf("  POST /api/v1/scans        - Create scan\n")
		fmt.Printf("  GET  /api/v1/hosts        - List hosts\n")
		fmt.Printf("  GET  /api/v1/discovery    - List discovery jobs\n")
		fmt.Printf("  GET  /api/v1/profiles     - List scan profiles\n")
		fmt.Printf("  GET  /api/v1/schedules    - List schedules\n")
		fmt.Printf("  GET  /api/v1/metrics      - Prometheus metrics\n")
		fmt.Printf("  GET  /api/v1/ws/scans     - WebSocket: scan updates\n")
		fmt.Printf("  GET  /api/v1/ws/discovery - WebSocket: discovery updates\n")
	}
}

func runAPIServer(cmd *cobra.Command, _ []string) error {
	logger := logging.Default()

	if verbose {
		fmt.Println("Starting scanorama API server...")
	}

	// Load and validate configuration
	cfg, err := loadAndValidateConfig(cmd)
	if err != nil {
		return err
	}

	printStartupInfo(cfg)

	// Setup database
	database, err := setupDatabase(cfg, logger.Logger)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := database.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to close database connection: %v\n", closeErr)
		}
	}()

	// Pass build info through to the API server so handlers can report it correctly.
	api.SetBuildInfo(version, commit, buildTime)

	// Create API server
	apiServer, err := api.New(cfg, database)
	if err != nil {
		return fmt.Errorf("failed to create API server: %w", err)
	}
	// Bind now, while still privileged and before any worker starts, so a
	// port conflict is reported here and privileges are dropped only after
	// the socket is bound.
	if err := apiServer.Listen(); err != nil {
		_ = apiServer.Stop()
		return fmt.Errorf("failed to start API server: %w", err)
	}
	if err := apiServer.ApplyDiscoveryConfig(context.Background()); err != nil {
		_ = apiServer.Stop()
		return fmt.Errorf("failed to start API server: %w", err)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	stopTimeout := addDuration(cfg.GetShutdownTimeout(), serverStopGrace)
	return serveUntilSignal(apiServer, sigChan, logger, stopTimeout, func() error {
		return announceAPIServer(cfg, logger)
	})
}

// announceAPIServer reports a started API server, then drops root privileges
// if daemon.user / daemon.group are configured. That must happen after the
// server is bound and all privileged initialisation is complete. Once
// dropped, the process cannot reclaim root: callers that need nmap
// SYN/OS-detection scans should leave both fields empty.
func announceAPIServer(cfg *config.Config, logger *logging.Logger) error {
	fmt.Printf("API server started successfully on %s\n", cfg.GetAPIAddress())
	fmt.Printf("Health check: %s/api/v1/health\n", cfg.GetAPIURL())
	fmt.Printf("API documentation: %s/\n", cfg.GetAPIURL())

	printAPIEndpoints()

	logger.Info("API server started", "address", cfg.GetAPIAddress())

	if err := daemon.DropPrivileges(
		cfg.Daemon.User,
		cfg.Daemon.Group,
		func(format string, args ...any) { logger.Info(fmt.Sprintf(format, args...)) },
	); err != nil {
		return fmt.Errorf("failed to drop privileges: %w", err)
	}
	return nil
}
