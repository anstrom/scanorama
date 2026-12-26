// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/logging"
)

const (
	// Default configuration constants.
	defaultDatabasePort         = 5432 // PostgreSQL default port
	defaultMaxConcurrentTargets = 100  // default max concurrent scan targets
	defaultConfigFile           = "config.yaml"
	// suggestionDistance is cobra's default edit distance for "did you mean".
	suggestionDistance = 2
	// appName is the binary name and the default database role/database name.
	appName = "scanorama"
	// Log outputs (logging.output) that name the standard streams.
	outputStdout = "stdout"
	outputStderr = "stderr"
)

var (
	cfgFile string
	verbose bool
)

// Build information - these will be set by ldflags during build.
var (
	version   = "dev"
	commit    = "none"
	buildTime = "unknown"
)

// rootCmd represents the base command when called without any subcommands.
var rootCmd = &cobra.Command{
	Use:   appName,
	Short: "Advanced Network Scanner",
	Long: `Scanorama is an advanced network scanning and discovery tool designed for
continuous network monitoring with OS-aware scanning capabilities, automated
scheduling, and robust database persistence.`,
	Version: getVersion(),
	// Uncomment the following line if your bare application
	// has an action associated with it:
	// Run: func(cmd *cobra.Command, args []string) { },
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	rejectUnknownSubcommands(rootCmd)
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig)
	// Where a command logs depends on which command it is. No command may set
	// a PersistentPreRun of its own: it would run instead of this one.
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, _ []string) { initLogging(cmd) }

	// Global flags
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is ./config.yaml)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")

	// Bind flags to viper
	if err := viper.BindPFlag("verbose", rootCmd.PersistentFlags().Lookup("verbose")); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to bind verbose flag: %v\n", err)
	}
}

// rejectUnknownSubcommands makes every command group under root fail on an
// argument that names none of its subcommands, where cobra prints the group's
// help and reports success. Call it once all commands have been added.
func rejectUnknownSubcommands(root *cobra.Command) {
	// Added by Execute otherwise, too late to be covered.
	root.InitDefaultCompletionCmd()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			if !sub.HasSubCommands() {
				continue
			}
			walk(sub)
			sub.Args = noUnknownSubcommand
			// cobra only checks the arguments of a command that runs.
			if !sub.Runnable() {
				sub.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
				// Keep the usage of a command that only groups others.
				sub.SetUsageTemplate(strings.Replace(sub.UsageTemplate(),
					"{{if .Runnable}}", "{{if and .Runnable (not .HasSubCommands)}}", 1))
			}
		}
	}
	walk(root)
}

// noUnknownSubcommand rejects any argument of a command group, worded like
// cobra's message for an unknown command of the root.
func noUnknownSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = suggestionDistance
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(suggestions, "\n\t")
	}
	return errors.New(msg)
}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	if cfgFile != "" {
		// Use config file from the flag.
		viper.SetConfigFile(cfgFile)
	} else {
		// Search for config in current directory
		viper.AddConfigPath(".")
		viper.SetConfigType("yaml")
		viper.SetConfigName("config")
	}

	// Read in environment variables that match
	viper.AutomaticEnv()
	viper.SetEnvPrefix("SCANORAMA")

	// Set defaults for common configuration
	setConfigDefaults()

	// If a config file is found, read it in.
	if err := viper.ReadInConfig(); err == nil {
		if verbose {
			fmt.Fprintln(os.Stderr, "Using config file:", viper.ConfigFileUsed())
		}
	}
}

// setConfigDefaults sets default values for configuration.
func setConfigDefaults() {
	// Database configuration
	viper.SetDefault("database.host", "localhost")
	viper.SetDefault("database.port", defaultDatabasePort)
	viper.SetDefault("database.database", appName)
	viper.SetDefault("database.username", appName)
	viper.SetDefault("database.ssl_mode", "require")

	// Scanning configuration
	viper.SetDefault("scanning.worker_pool_size", 10)
	viper.SetDefault("scanning.scan_mode", "syn")
	viper.SetDefault("scanning.max_concurrent_targets", defaultMaxConcurrentTargets)

	// Logging configuration
	viper.SetDefault("logging.level", "info")
	viper.SetDefault("logging.format", "text")
	viper.SetDefault("logging.output", "stdout")
}

// getVersion returns the version string.
func getVersion() string {
	return fmt.Sprintf("%s (commit: %s, built: %s)", version, commit, buildTime)
}

// SetVersion sets the version information (called from main).
func SetVersion(v, c, bt string) {
	version = v
	commit = c
	buildTime = bt
	rootCmd.Version = getVersion()
}

// commandRole says what a command's stdout is for, and with it where the
// command logs.
type commandRole int

const (
	// roleClient prints its result on stdout.
	roleClient commandRole = iota
	// roleServer runs the service in the foreground.
	roleServer
	// roleProtocol speaks a protocol on stdout.
	roleProtocol
)

// roleOf classifies cmd. A command not named here is a client.
func roleOf(cmd *cobra.Command) commandRole {
	switch cmd {
	case apiCmd, daemonStartCmd:
		return roleServer
	case mcpCmd:
		return roleProtocol
	default:
		return roleClient
	}
}

// logOutput is where a command of this role logs, given logging.output.
// Stdout holds nothing but a client's result or a protocol's messages.
func (r commandRole) logOutput(configured string) string {
	switch {
	case r == roleServer:
		return configured
	// Whatever is configured: a path can name stdout too (/dev/stdout).
	case r == roleProtocol, configured == outputStdout:
		return outputStderr
	}
	return configured
}

// fallbackLogger is the logger used when the configured one cannot be set up.
func fallbackLogger(role commandRole) *logging.Logger {
	cfg := logging.DefaultConfig()
	cfg.Output = role.logOutput(cfg.Output)
	// Logging to a standard stream cannot fail.
	logger, _ := logging.New(cfg)
	return logger
}

// initLogging initializes structured logging for cmd based on configuration.
func initLogging(cmd *cobra.Command) {
	role := roleOf(cmd)
	// Try to load full config for logging settings
	cfg, err := config.Load(viper.ConfigFileUsed())
	if err != nil {
		// If config loading fails, use default logging
		logging.SetDefault(fallbackLogger(role))
		return
	}

	// The first messages of daemon start must already go to its --log-file.
	applyLogFileFlag(daemonStartCmd, cfg)

	// Convert config logging to our logging config
	logConfig := logging.Config{
		Level:     logging.LogLevel(cfg.Logging.Level),
		Format:    logging.LogFormat(cfg.Logging.Format),
		Output:    role.logOutput(cfg.Logging.Output),
		AddSource: cfg.Logging.Level == "debug",
	}

	// Create logger
	logger, err := logging.New(logConfig)
	if err != nil {
		// Fall back to default if creation fails
		logger = fallbackLogger(role)
		fmt.Fprintf(os.Stderr, "Warning: failed to initialize logging: %v\n", err)
	}

	// Set as default logger
	logging.SetDefault(logger)

	// Log initialization if verbose
	if verbose {
		logging.Info("Structured logging initialized", "level", cfg.Logging.Level, "format", cfg.Logging.Format)
	}
}

// getConfigFilePath returns the config file path from viper or default.
func getConfigFilePath() string {
	if configFile := viper.ConfigFileUsed(); strings.TrimSpace(configFile) != "" {
		return configFile
	}
	// Fallback to default if no config file was loaded
	return defaultConfigFile
}
