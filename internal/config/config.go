// Package config provides configuration management for scanorama.
// It handles loading configuration from files, environment variables,
// and provides default values for various components.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const (
	// Default timeout and retry values.
	defaultShutdownTimeoutSec = 30
	defaultRetryDelaySec      = 30
	defaultRequestTimeoutSec  = 30
	defaultMaxRetries         = 3
	defaultBackoffMultiplier  = 2.0

	// Default scanning configuration values.
	defaultWorkerPoolSize       = 10
	defaultScanTimeoutMin       = 10
	defaultMaxConcurrentTargets = 100
	defaultRequestsPerSecond    = 100
	defaultBurstSize            = 200

	// Default API configuration.
	defaultAPIPort        = 8080
	defaultMaxRequestSize = 10 * 1024 * 1024 // 10MB

	// Default logging configuration.
	defaultMaxSizeMB  = 100
	defaultMaxBackups = 5
	defaultMaxAgeDays = 30

	// Security validation constants.
	maxConfigSize      = 10 * 1024 * 1024 // Maximum config file size (10MB)
	maxContentSize     = 5 * 1024 * 1024  // Maximum config content size (5MB)
	maxPathLength      = 4096             // Maximum file path length
	permissionsMask    = 0o777            // File permissions mask for validation
	permWorldReadWrite = 0o006            // "other" read and write bits
	permGroupWrite     = 0o020            // group write bit
)

// Default configuration values.
const (
	DefaultPostgresPort    = 5432
	DefaultMaxOpenConns    = 25
	DefaultMaxIdleConns    = 5
	DefaultConnMaxLifetime = 5 * time.Minute
	DefaultConnMaxIdleTime = 5 * time.Minute
	DefaultDirPermissions  = 0o750
	DefaultFilePermissions = 0o600
)

const (
	defaultScanMode         = validScanSYN
	defaultAPIHost          = "127.0.0.1"
	defaultDiscoveryMethod  = validDiscoveryPing
	defaultDiscoveryTimeout = "30s"
	defaultLogLevel         = validLogInfo
	defaultLogFormat        = validLogText
)

// Config represents the application configuration.
type Config struct {
	// Daemon configuration
	Daemon DaemonConfig `yaml:"daemon" json:"daemon"`

	// Database configuration
	Database db.Config `yaml:"database" json:"database"`

	// Scanning configuration
	Scanning ScanningConfig `yaml:"scanning" json:"scanning"`

	// API configuration
	API APIConfig `yaml:"api" json:"api"`

	// Discovery configuration
	Discovery DiscoveryConfig `yaml:"discovery" json:"discovery"`

	// Logging configuration
	Logging LoggingConfig `yaml:"logging" json:"logging"`
}

// DaemonConfig holds daemon-specific settings.
type DaemonConfig struct {
	// PID file location
	PIDFile string `yaml:"pid_file" json:"pid_file"`

	// Working directory
	WorkDir string `yaml:"work_dir" json:"work_dir"`

	// User to run as (for privilege dropping)
	User string `yaml:"user" json:"user"`

	// Group to run as
	Group string `yaml:"group" json:"group"`

	// Daemonize is ignored: the daemon no longer forks to the background. The key is
	// still read so existing configs load; true only produces a warning.
	Daemonize bool `yaml:"daemonize" json:"daemonize"`

	// Graceful shutdown timeout
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" json:"shutdown_timeout"`
}

// ScanningConfig holds scanning-related settings.
type ScanningConfig struct {
	// Number of concurrent scanning workers
	WorkerPoolSize int `yaml:"worker_pool_size" json:"worker_pool_size"`

	// Default scan interval for targets
	DefaultInterval time.Duration `yaml:"default_interval" json:"default_interval"`

	// Maximum scan timeout per target
	MaxScanTimeout time.Duration `yaml:"max_scan_timeout" json:"max_scan_timeout"`

	// Default ports to scan
	DefaultPorts string `yaml:"default_ports" json:"default_ports"`

	// Preferred scan mode
	ScanMode string `yaml:"scan_mode" json:"scan_mode"`

	// Maximum concurrent targets per job
	MaxConcurrentTargets int `yaml:"max_concurrent_targets" json:"max_concurrent_targets"`

	// Enable service detection
	EnableServiceDetection bool `yaml:"enable_service_detection" json:"enable_service_detection"`

	// Enable OS detection
	EnableOSDetection bool `yaml:"enable_os_detection" json:"enable_os_detection"`

	// Retry configuration
	Retry RetryConfig `yaml:"retry" json:"retry"`

	// Rate limiting
	RateLimit RateLimitConfig `yaml:"rate_limit" json:"rate_limit"`

	// SNMPCommunity is the SNMPv2c community string used for post-scan SNMP
	// enrichment. Defaults to "public".
	SNMPCommunity string `yaml:"snmp_community" json:"snmp_community"`

	// NmapMinVersion is the oldest nmap that does not draw an "outdated"
	// warning at startup and on the admin status page, such as "7.95". Empty
	// means nmapexec.RecommendedMinVersion. An older nmap still runs.
	NmapMinVersion string `yaml:"nmap_min_version" json:"nmap_min_version"`
}

// NmapMinimum returns the configured minimum nmap version, or the
// recommended one when none is set.
func (c *ScanningConfig) NmapMinimum() string {
	if v := strings.TrimSpace(c.NmapMinVersion); v != "" {
		return v
	}
	return nmapexec.RecommendedMinVersion
}

// RetryConfig holds retry settings for failed scans.
type RetryConfig struct {
	// Maximum number of retries
	MaxRetries int `yaml:"max_retries" json:"max_retries"`

	// Delay between retries
	RetryDelay time.Duration `yaml:"retry_delay" json:"retry_delay"`

	// Exponential backoff multiplier
	BackoffMultiplier float64 `yaml:"backoff_multiplier" json:"backoff_multiplier"`
}

// RateLimitConfig holds rate limiting settings.
type RateLimitConfig struct {
	// Enable rate limiting
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Requests per second
	RequestsPerSecond int `yaml:"requests_per_second" json:"requests_per_second"`

	// Burst size
	BurstSize int `yaml:"burst_size" json:"burst_size"`
}

// APIConfig holds API server settings.
type APIConfig struct {
	// Enable API server
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Listen host
	Host string `yaml:"host" json:"host"`

	// Listen port
	Port int `yaml:"port" json:"port"`

	// HTTP timeouts
	ReadTimeout  time.Duration `yaml:"read_timeout" json:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout" json:"write_timeout"`
	IdleTimeout  time.Duration `yaml:"idle_timeout" json:"idle_timeout"`

	// Maximum header size
	MaxHeaderBytes int `yaml:"max_header_bytes" json:"max_header_bytes"`

	// Enable TLS
	TLS TLSConfig `yaml:"tls" json:"tls"`

	// Authentication settings
	AuthEnabled bool     `yaml:"auth_enabled" json:"auth_enabled"`
	APIKeys     []string `yaml:"api_keys" json:"api_keys"`

	// AllowCatalogWrites permits authenticated private catalog confirmations.
	AllowCatalogWrites bool `yaml:"allow_catalog_writes" json:"allow_catalog_writes"`

	// OIDC signs web UI users in through an OpenID Connect provider
	// (e.g. Microsoft Entra ID). Needs auth_enabled.
	OIDC OIDCConfig `yaml:"oidc" json:"oidc"`

	// CORS settings
	EnableCORS  bool     `yaml:"enable_cors" json:"enable_cors"`
	CORSOrigins []string `yaml:"cors_origins" json:"cors_origins"`

	// Rate limiting
	RateLimitEnabled  bool          `yaml:"rate_limit_enabled" json:"rate_limit_enabled"`
	RateLimitRequests int           `yaml:"rate_limit_requests" json:"rate_limit_requests"`
	RateLimitWindow   time.Duration `yaml:"rate_limit_window" json:"rate_limit_window"`

	// TrustedProxies lists the CIDR blocks or IPs of reverse proxies whose
	// X-Forwarded-For and X-Real-IP headers are honored. Empty trusts nobody.
	TrustedProxies []string `yaml:"trusted_proxies" json:"trusted_proxies"`

	// Request timeout (deprecated, use ReadTimeout)
	RequestTimeout time.Duration `yaml:"request_timeout" json:"request_timeout"`

	// Largest request body accepted, in bytes; 0 means the default
	MaxRequestSize int64 `yaml:"max_request_size" json:"max_request_size"`
}

// OIDCConfig configures OpenID Connect sign-in for the web UI.
type OIDCConfig struct {
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Issuer is the provider's issuer URL, pinned to one tenant, e.g.
	// https://login.microsoftonline.com/<tenant-id>/v2.0.
	Issuer string `yaml:"issuer" json:"issuer"`

	ClientID string `yaml:"client_id" json:"client_id"`
	// ClientSecret, or ClientSecretFile naming a file that holds it (one of
	// the two). Surrounding whitespace in the file is ignored.
	ClientSecret     string `yaml:"client_secret" json:"-"`
	ClientSecretFile string `yaml:"client_secret_file" json:"client_secret_file"`

	// RedirectURL is the callback registered with the provider:
	// https://<host>/api/v1/auth/oidc/callback.
	RedirectURL string `yaml:"redirect_url" json:"redirect_url"`

	// Scopes requested; default openid, profile, email.
	Scopes []string `yaml:"scopes" json:"scopes"`

	// RoleClaim is the ID token claim holding roles; default "roles"
	// (Entra app roles).
	RoleClaim string `yaml:"role_claim" json:"role_claim"`

	// RoleMap maps claim values to admin, operator or readonly. Default:
	// Scanorama.Admin, Scanorama.Operator and Scanorama.Reader.
	RoleMap map[string]string `yaml:"role_map" json:"role_map"`

	// ButtonLabel completes "Sign in with ..." in the web UI; default
	// "Microsoft".
	ButtonLabel string `yaml:"button_label" json:"button_label"`
}

// UnmarshalJSON reads client_secret from JSON config files. The field is
// tagged json:"-" so the secret never appears in JSON output, which would
// otherwise also make strict JSON decoding reject it as unknown.
func (c *OIDCConfig) UnmarshalJSON(data []byte) error {
	type plain OIDCConfig
	var in struct {
		plain
		ClientSecret string `json:"client_secret"`
	}
	// Keep what is already set, by a default or an environment variable, for
	// the keys the file leaves out.
	in.plain, in.ClientSecret = plain(*c), c.ClientSecret
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&in); err != nil {
		return err
	}
	*c = OIDCConfig(in.plain)
	c.ClientSecret = in.ClientSecret
	return nil
}

// DefaultOIDCButtonLabel completes "Sign in with ..." when none is configured.
const DefaultOIDCButtonLabel = "Microsoft"

// Label returns the sign-in button label.
func (c *OIDCConfig) Label() string {
	if strings.TrimSpace(c.ButtonLabel) == "" {
		return DefaultOIDCButtonLabel
	}
	return strings.TrimSpace(c.ButtonLabel)
}

// ResolveClientSecret returns the client secret, read from ClientSecretFile
// when that is set.
func (c *OIDCConfig) ResolveClientSecret() (string, error) {
	if c.ClientSecretFile == "" {
		return c.ClientSecret, nil
	}
	data, err := os.ReadFile(c.ClientSecretFile)
	if err != nil {
		return "", fmt.Errorf("read api.oidc.client_secret_file: %w", err)
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" {
		return "", fmt.Errorf("api.oidc.client_secret_file %s is empty", c.ClientSecretFile)
	}
	return secret, nil
}

// TLSConfig holds TLS settings.
type TLSConfig struct {
	// Enable TLS
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Certificate file path
	CertFile string `yaml:"cert_file" json:"cert_file"`

	// Private key file path
	KeyFile string `yaml:"key_file" json:"key_file"`

	// CAFile names a CA for client certificates, which the server does not
	// support: validation rejects it when TLS is enabled.
	CAFile string `yaml:"ca_file" json:"ca_file"`
}

// LoggingConfig holds logging settings.
type LoggingConfig struct {
	// Log level (debug, info, warn, error)
	Level string `yaml:"level" json:"level"`

	// Log format (text, json)
	Format string `yaml:"format" json:"format"`

	// Log output (stdout, stderr, file path)
	Output string `yaml:"output" json:"output"`

	// Log file rotation
	Rotation RotationConfig `yaml:"rotation" json:"rotation"`

	// Enable structured logging
	Structured bool `yaml:"structured" json:"structured"`

	// Enable request logging for API
	RequestLogging bool `yaml:"request_logging" json:"request_logging"`
}

// RotationConfig holds log rotation settings.
type RotationConfig struct {
	// Enable log rotation
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Maximum file size in MB
	MaxSizeMB int `yaml:"max_size_mb" json:"max_size_mb"`

	// Maximum number of backup files
	MaxBackups int `yaml:"max_backups" json:"max_backups"`

	// Maximum age in days
	MaxAgeDays int `yaml:"max_age_days" json:"max_age_days"`

	// Compress rotated files
	Compress bool `yaml:"compress" json:"compress"`
}

// DiscoveryConfig contains discovery engine configuration.
type DiscoveryConfig struct {
	// Predefined networks to discover
	Networks []NetworkConfig `yaml:"networks" json:"networks"`

	// Global exclusions applied to all networks
	GlobalExclusions []string `yaml:"global_exclusions" json:"global_exclusions"`

	// Default discovery settings
	Defaults DiscoveryDefaults `yaml:"defaults" json:"defaults"`

	// Enable automatic network seeding from config
	AutoSeed bool `yaml:"auto_seed" json:"auto_seed"`
}

// NetworkConfig defines a network to be discovered.
type NetworkConfig struct {
	// Network name (must be unique)
	Name string `yaml:"name" json:"name"`

	// CIDR notation (e.g., "192.168.1.0/24")
	CIDR string `yaml:"cidr" json:"cidr"`

	// Discovery method (ping, tcp, arp)
	Method string `yaml:"method" json:"method"`

	// Cron schedule for automatic discovery (optional)
	Schedule string `yaml:"schedule" json:"schedule"`

	// Description of the network
	Description string `yaml:"description" json:"description"`

	// Network-specific exclusions
	Exclusions []string `yaml:"exclusions" json:"exclusions"`

	// Enable/disable this network
	Enabled bool `yaml:"enabled" json:"enabled"`

	// Custom ports for TCP discovery
	Ports string `yaml:"ports" json:"ports"`
}

// DiscoveryDefaults contains default discovery settings.
type DiscoveryDefaults struct {
	// Default discovery method
	Method string `yaml:"method" json:"method"`

	// Default timeout for discovery operations
	Timeout string `yaml:"timeout" json:"timeout"`

	// Default schedule for networks without explicit schedule
	Schedule string `yaml:"schedule" json:"schedule"`

	// Default ports for TCP discovery
	Ports string `yaml:"ports" json:"ports"`
}

// Default returns the default configuration with database credentials
// loaded from environment variables if available.
func Default() *Config {
	return &Config{
		Daemon:    defaultDaemonConfig(),
		Database:  getDatabaseConfigFromEnv(),
		Scanning:  defaultScanningConfig(),
		API:       defaultAPIConfig(),
		Discovery: defaultDiscoveryConfig(),
		Logging:   defaultLoggingConfig(),
	}
}

// defaultDaemonConfig returns the default daemon configuration.
func defaultDaemonConfig() DaemonConfig {
	return DaemonConfig{
		PIDFile:         getEnvString("SCANORAMA_PID_FILE", "/var/run/scanorama.pid"),
		WorkDir:         getEnvString("SCANORAMA_WORK_DIR", "/var/lib/scanorama"),
		User:            getEnvString("SCANORAMA_USER", ""),
		Group:           getEnvString("SCANORAMA_GROUP", ""),
		Daemonize:       false,
		ShutdownTimeout: defaultShutdownTimeoutSec * time.Second,
	}
}

// defaultScanningConfig returns the default scanning configuration.
func defaultScanningConfig() ScanningConfig {
	return ScanningConfig{
		WorkerPoolSize:         defaultWorkerPoolSize,
		DefaultInterval:        1 * time.Hour,
		MaxScanTimeout:         defaultScanTimeoutMin * time.Minute,
		DefaultPorts:           "22,80,443,8080,8443",
		ScanMode:               defaultScanMode,
		MaxConcurrentTargets:   defaultMaxConcurrentTargets,
		EnableServiceDetection: true,
		EnableOSDetection:      false,
		Retry: RetryConfig{
			MaxRetries:        defaultMaxRetries,
			RetryDelay:        defaultRetryDelaySec * time.Second,
			BackoffMultiplier: defaultBackoffMultiplier,
		},
		RateLimit: RateLimitConfig{
			Enabled:           true,
			RequestsPerSecond: defaultRequestsPerSecond,
			BurstSize:         defaultBurstSize,
		},
		SNMPCommunity: "public",
	}
}

// defaultAPIConfig returns the default API configuration.
func defaultAPIConfig() APIConfig {
	return APIConfig{
		Enabled:        true,
		Host:           defaultAPIHost,
		Port:           defaultAPIPort,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20, // 1 MB
		TLS: TLSConfig{
			Enabled:  false,
			CertFile: "",
			KeyFile:  "",
			CAFile:   "",
		},
		AuthEnabled:       false,
		APIKeys:           []string{},
		EnableCORS:        true,
		CORSOrigins:       []string{"*"},
		RateLimitEnabled:  true,
		RateLimitRequests: 300,
		RateLimitWindow:   time.Minute,
		RequestTimeout:    defaultRequestTimeoutSec * time.Second,
		MaxRequestSize:    defaultMaxRequestSize,
	}
}

// defaultDiscoveryConfig returns the default discovery configuration.
func defaultDiscoveryConfig() DiscoveryConfig {
	return DiscoveryConfig{
		Networks:         []NetworkConfig{},
		GlobalExclusions: []string{},
		Defaults: DiscoveryDefaults{
			Method:   defaultDiscoveryMethod,
			Timeout:  defaultDiscoveryTimeout,
			Schedule: "0 */12 * * *", // Twice daily
			Ports:    "22,80,443,8080,8443,3389,5432,6379",
		},
		AutoSeed: true,
	}
}

// defaultLoggingConfig returns the default logging configuration.
func defaultLoggingConfig() LoggingConfig {
	return LoggingConfig{
		Level:  defaultLogLevel,
		Format: defaultLogFormat,
		Output: outputStdout,
		Rotation: RotationConfig{
			Enabled:    false,
			MaxSizeMB:  defaultMaxSizeMB,
			MaxBackups: defaultMaxBackups,
			MaxAgeDays: defaultMaxAgeDays,
			Compress:   true,
		},
		Structured:     false,
		RequestLogging: true,
	}
}

// getEnvString gets a string value from environment variable with fallback.
func getEnvString(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// getEnvInt gets an integer value from environment variable with fallback.
func getEnvInt(key string, fallback int) int {
	if value := os.Getenv(key); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return fallback
}

// getEnvDuration gets a duration value from environment variable with fallback.
func getEnvDuration(key string, fallback time.Duration) time.Duration {
	if value := os.Getenv(key); value != "" {
		if parsed, err := time.ParseDuration(value); err == nil {
			return parsed
		}
	}
	return fallback
}

// getDatabaseConfigFromEnv creates database config from environment variables.
func getDatabaseConfigFromEnv() db.Config {
	return db.Config{
		Host:            getEnvString("SCANORAMA_DB_HOST", "localhost"),
		Port:            getEnvInt("SCANORAMA_DB_PORT", DefaultPostgresPort),
		Database:        getEnvString("SCANORAMA_DB_NAME", ""),
		Username:        getEnvString("SCANORAMA_DB_USER", ""),
		Password:        getEnvString("SCANORAMA_DB_PASSWORD", ""),
		SSLMode:         getEnvString("SCANORAMA_DB_SSLMODE", sslModeDisable),
		MaxOpenConns:    getEnvInt("SCANORAMA_DB_MAX_OPEN_CONNS", DefaultMaxOpenConns),
		MaxIdleConns:    getEnvInt("SCANORAMA_DB_MAX_IDLE_CONNS", DefaultMaxIdleConns),
		ConnMaxLifetime: getEnvDuration("SCANORAMA_DB_CONN_MAX_LIFETIME", DefaultConnMaxLifetime),
		ConnMaxIdleTime: getEnvDuration("SCANORAMA_DB_CONN_MAX_IDLE_TIME", DefaultConnMaxIdleTime),
	}
}

// Load loads configuration from a file.
func Load(path string) (*Config, error) {
	// Validate path for security
	if err := validateConfigPath(path); err != nil {
		return nil, fmt.Errorf("invalid config path: %w", err)
	}

	// Start with defaults and environment variables
	config := Default()
	fromEnv, invalidEnv := applyEnv(config)

	// Check if file exists and get file info for security validation
	fileInfo, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("config file not found: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to access config file: %w", err)
	}

	// Validate file size (max 10MB to prevent DoS)
	const maxConfigSize = 10 * 1024 * 1024
	if fileInfo.Size() > maxConfigSize {
		return nil, fmt.Errorf("config file too large: %d bytes (max %d bytes)", fileInfo.Size(), maxConfigSize)
	}

	// Validate file permissions for security
	if err := validateConfigPermissions(fileInfo); err != nil {
		return nil, fmt.Errorf("insecure config file permissions: %w", err)
	}

	// Read file with size limit
	data, err := os.ReadFile(path) //nolint:gosec // path and permissions are validated
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	// Validate content before parsing
	if err := validateConfigContent(data); err != nil {
		return nil, fmt.Errorf("invalid config content: %w", err)
	}

	// Parse based on file extension with strict options
	unmarshal := safeYAMLUnmarshal
	switch filepath.Ext(path) {
	case ".yaml", ".yml":
		if err := decodeYAMLConfig(path, data, config); err != nil {
			return nil, fmt.Errorf("failed to parse YAML config: %w", err)
		}
	case ".json":
		unmarshal = safeJSONUnmarshal
		if err := unmarshal(data, config); err != nil {
			return nil, fmt.Errorf("failed to parse JSON config: %w", err)
		}
	default:
		// Default to YAML with strict parsing
		if err := decodeYAMLConfig(path, data, config); err != nil {
			return nil, fmt.Errorf("failed to parse config (assumed YAML): %w", err)
		}
	}

	overridden, err := resolveInvalidEnv(invalidEnv, func(c *Config) error { return unmarshal(data, c) })
	if err != nil {
		return nil, fmt.Errorf("invalid environment variable: %w", err)
	}
	fromEnv, secretOverridden := resolveOIDCSecret(&config.API.OIDC, fromEnv)
	overridden = append(overridden, secretOverridden...)
	warnEnvOverridden(path, append(overridden, resolveEnv(fromEnv)...))

	// Validate and normalize configuration (lowercasing, path cleaning, etc.).
	// Warnings are non-fatal; only hard errors abort loading.
	if result := ValidateAndNormalize(config); result.HasErrors() {
		return nil, fmt.Errorf("invalid configuration: %w", result.AsError())
	}

	return config, nil
}

// Save saves configuration to a file.
func (c *Config) Save(path string) error {
	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, DefaultDirPermissions); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Marshal to YAML
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// Write file
	if err := os.WriteFile(path, data, DefaultFilePermissions); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}

// validateConfigPath validates that the config path is safe to use.
func validateConfigPath(path string) error {
	// Clean the path
	cleanPath := filepath.Clean(path)

	// Check for directory traversal patterns
	if filepath.IsAbs(cleanPath) {
		// For absolute paths, ensure they don't contain .. components
		if filepath.Dir(cleanPath) != filepath.Dir(path) {
			return fmt.Errorf("path contains directory traversal")
		}
	} else {
		// For relative paths, ensure they don't escape the current directory
		if cleanPath != "" && cleanPath[0] == '.' && len(cleanPath) > 1 && cleanPath[1] == '.' {
			return fmt.Errorf("path contains directory traversal")
		}
	}

	// Additional security checks
	if len(path) > maxPathLength {
		return fmt.Errorf("path too long: %d characters (max %d)", len(path), maxPathLength)
	}

	// Check for null bytes (path injection)
	for i, char := range path {
		if char == 0 {
			return fmt.Errorf("null byte in path at position %d", i)
		}
	}

	// Validate file extension
	ext := filepath.Ext(cleanPath)
	allowedExtensions := map[string]bool{
		".yaml": true,
		".yml":  true,
		".json": true,
		"":      true, // Allow no extension for default config files
	}
	if !allowedExtensions[ext] {
		return fmt.Errorf("unsupported config file extension: %s", ext)
	}

	return nil
}

// validateConfigPermissions validates that config file has secure permissions
func validateConfigPermissions(fileInfo os.FileInfo) error {
	mode := fileInfo.Mode()

	// The config holds credentials: nobody outside the owner and group may read
	// or write it. Group read is fine; the packaged layout is root:scanorama 0640.
	if mode&permWorldReadWrite != 0 {
		return fmt.Errorf("config file has insecure permissions %o: should not be world-readable or writable",
			mode&permissionsMask)
	}

	if mode&permGroupWrite != 0 {
		return fmt.Errorf("config file has insecure permissions %o: should not be group-writable", mode&permissionsMask)
	}

	return nil
}

// validateConfigContent performs basic validation on config file content
func validateConfigContent(data []byte) error {
	// Check for minimum content
	if len(data) == 0 {
		return fmt.Errorf("config file is empty")
	}

	// Check for extremely large content
	if len(data) > maxContentSize {
		return fmt.Errorf("config content too large: %d bytes (max %d)", len(data), maxContentSize)
	}

	// Check for binary content (basic heuristic)
	nullCount := 0
	for _, b := range data {
		if b == 0 {
			nullCount++
		}
	}
	if nullCount > 0 && len(data) > 0 && float64(nullCount)/float64(len(data)) > 0.01 {
		return fmt.Errorf("config file appears to contain binary data")
	}

	return nil
}

// safeYAMLUnmarshal performs secure YAML unmarshaling with restrictions
func safeYAMLUnmarshal(data []byte, dest interface{}) error {
	// Use secure unmarshaling while allowing field name flexibility for compatibility
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	// Note: KnownFields(true) is disabled to allow field name flexibility
	// Security is maintained through content validation and size limits

	if err := decoder.Decode(dest); err != nil {
		return fmt.Errorf("YAML decode error: %w", err)
	}

	return nil
}

// warnedUnknownKeys records the config contents already reported by
// decodeYAMLConfig, keyed by path and content hash. The CLI loads the same file
// more than once per command (logging setup, then the command itself); each
// version of a file is reported once per process, so an edited file that is
// reloaded is checked again.
var warnedUnknownKeys sync.Map

// decodeYAMLConfig decodes data into dest and, the first time a given file is
// decoded, logs a warning for every key that no Config field reads.
func decodeYAMLConfig(path string, data []byte, dest *Config) error {
	if err := safeYAMLUnmarshal(data, dest); err != nil {
		return err
	}
	key := fmt.Sprintf("%s:%x", path, sha256.Sum256(data))
	if _, seen := warnedUnknownKeys.LoadOrStore(key, struct{}{}); seen {
		return nil
	}
	for _, msg := range unknownYAMLKeys(data) {
		slog.Warn("Ignoring unknown config key", "file", path, "detail", msg)
	}
	return nil
}

// unknownYAMLKeys returns one message per key in data that no Config field
// reads. safeYAMLUnmarshal ignores such keys, so a misspelled or obsolete key
// would otherwise fall back to its default without any feedback. Returns nil
// for invalid YAML; the regular decode reports that.
func unknownYAMLKeys(data []byte) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var probe Config
	var typeErr *yaml.TypeError
	if !errors.As(decoder.Decode(&probe), &typeErr) {
		return nil
	}
	unknown := make([]string, 0, len(typeErr.Errors))
	for _, msg := range typeErr.Errors {
		if strings.Contains(msg, " not found in type ") {
			unknown = append(unknown, msg)
		}
	}
	return unknown
}

// safeJSONUnmarshal performs secure JSON unmarshaling with restrictions
func safeJSONUnmarshal(data []byte, dest interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber() // Prevent float precision issues

	if err := decoder.Decode(dest); err != nil {
		return fmt.Errorf("JSON decode error: %w", err)
	}

	return nil
}

// Validate validates the full configuration, returning the first hard error
// found across all sections. Warnings (e.g. missing optional fields) are
// silently discarded. Call ValidateConfig directly when you need the full
// ValidationResult including warnings.
func (c *Config) Validate() error {
	return ValidateConfig(c).AsError()
}

// GetDatabaseConfig returns the database configuration.
func (c *Config) GetDatabaseConfig() db.Config {
	return c.Database
}

// GetShutdownTimeout returns daemon.shutdown_timeout, or the default when it is
// not set or there is no configuration.
func (c *Config) GetShutdownTimeout() time.Duration {
	if c == nil || c.Daemon.ShutdownTimeout <= 0 {
		return defaultShutdownTimeoutSec * time.Second
	}
	return c.Daemon.ShutdownTimeout
}

// GetAPIAddress returns the full API address.
func (c *Config) GetAPIAddress() string {
	return fmt.Sprintf("%s:%d", c.API.Host, c.API.Port)
}

// GetAPIURL returns the URL of the API server, https when TLS is enabled.
func (c *Config) GetAPIURL() string {
	scheme := "http"
	if c.API.TLS.Enabled {
		scheme = "https"
	}
	host := strings.Trim(c.API.Host, "[]") // JoinHostPort adds them to an IPv6 address
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(c.API.Port))
}

// IsAPIEnabled returns true if API server is enabled.
func (c *Config) IsAPIEnabled() bool {
	return c.API.Enabled
}
