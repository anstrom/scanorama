//go:build integration

package db

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"
)

const trueString = "true"

// getTestConfigs returns a prioritized list of database configurations to try.
// It prefers environment variables, then config files, then hardcoded defaults.
func getTestConfigs() []Config {
	isCI := os.Getenv("GITHUB_ACTIONS") == trueString
	isDebug := os.Getenv("DB_DEBUG") == trueString

	const defaultPort = 5433

	configs := []Config{
		{
			Host:            getEnvOrDefault("TEST_DB_HOST", "localhost"),
			Port:            getEnvIntOrDefault("TEST_DB_PORT", defaultPort),
			Database:        getEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
			Username:        getEnvOrDefault("TEST_DB_USER", "test_user"),
			Password:        getEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
			SSLMode:         "disable",
			MaxOpenConns:    2,
			MaxIdleConns:    2,
			ConnMaxLifetime: time.Minute,
			ConnMaxIdleTime: time.Minute,
		},
		{
			Host:            getEnvOrDefault("DEV_DB_HOST", "localhost"),
			Port:            getEnvIntOrDefault("DEV_DB_PORT", defaultPort),
			Database:        getEnvOrDefault("DEV_DB_NAME", "scanorama_dev"),
			Username:        getEnvOrDefault("DEV_DB_USER", "scanorama_dev"),
			Password:        getEnvOrDefault("DEV_DB_PASSWORD", "dev_password"),
			SSLMode:         "disable",
			MaxOpenConns:    2,
			MaxIdleConns:    2,
			ConnMaxLifetime: time.Minute,
			ConnMaxIdleTime: time.Minute,
		},
	}

	if !hasEnvOverrides() {
		var fileConfig Config
		var err error
		if isCI {
			fileConfig, err = loadDBConfigFromFile("ci")
		} else {
			fileConfig, err = loadDBConfigFromFile("test")
		}
		if err == nil {
			configs = append([]Config{fileConfig}, configs...)
		}
	}

	if isDebug {
		for i, cfg := range configs {
			fmt.Printf("Database config %d: host=%s port=%d user=%s db=%s\n",
				i+1, cfg.Host, cfg.Port, cfg.Username, cfg.Database)
		}
	}

	return configs
}

// hasEnvOverrides reports whether any DB environment variables have been set.
func hasEnvOverrides() bool {
	for _, key := range []string{
		"TEST_DB_HOST", "TEST_DB_PORT", "TEST_DB_NAME",
		"TEST_DB_USER", "TEST_DB_PASSWORD",
	} {
		if _, ok := os.LookupEnv(key); ok {
			return true
		}
	}
	return false
}

// loadDBConfigFromFile loads a database configuration from
// test/fixtures/database.yml for the given environment label (e.g. "test", "ci").
func loadDBConfigFromFile(env string) (Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		return Config{}, err
	}

	candidates := []string{
		filepath.Join(wd, "..", "..", "test", "fixtures", "database.yml"),
		filepath.Join(wd, "..", "test", "fixtures", "database.yml"),
		filepath.Join(wd, "test", "fixtures", "database.yml"),
	}

	var configFile string
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			configFile = p
			break
		}
	}
	if configFile == "" {
		return Config{}, fmt.Errorf("database.yml not found in any candidate path")
	}

	data, err := os.ReadFile(configFile)
	if err != nil {
		return Config{}, err
	}

	var configs map[string]Config
	if err := yaml.Unmarshal(data, &configs); err != nil {
		return Config{}, err
	}

	cfg, ok := configs[env]
	if !ok {
		return Config{}, fmt.Errorf("environment %q not found in database.yml", env)
	}
	return cfg, nil
}

// getEnvOrDefault returns the value of key from the environment, or defaultValue
// if the variable is unset or empty.
func getEnvOrDefault(key, defaultValue string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		if os.Getenv("DB_DEBUG") == trueString {
			fmt.Printf("Using environment variable %s=%s\n", key, val)
		}
		return val
	}
	return defaultValue
}

// getEnvIntOrDefault returns the integer value of key from the environment, or
// defaultValue if the variable is unset, empty, or not parseable as an int.
func getEnvIntOrDefault(key string, defaultValue int) int {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		var n int
		if _, err := fmt.Sscanf(val, "%d", &n); err == nil {
			if os.Getenv("DB_DEBUG") == trueString {
				fmt.Printf("Using environment variable %s=%d\n", key, n)
			}
			return n
		}
	}
	if os.Getenv("DB_DEBUG") == trueString {
		fmt.Printf("Using default value for %s=%d\n", key, defaultValue)
	}
	return defaultValue
}
