// Package helpers provides testing utilities for database connections,
// environment setup, and test data management for Scanorama integration tests.
package helpers

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	_ "github.com/lib/pq"
)

// Constants for database testing.
const (
	defaultPostgreSQLPort = 5433
	dbConnectionTimeout   = 5 * time.Second
	minRequiredTables     = 3
	retryDelay            = 500 * time.Millisecond
)

// DatabaseConfig represents a database configuration for testing.
type DatabaseConfig struct {
	Host     string
	Port     int
	Database string
	Username string
	Password string
	SSLMode  string
}

// GetTestDatabaseConfigs returns a list of database configurations to try for testing.
// It tries test database first, then development database as fallback.
func GetTestDatabaseConfigs() []DatabaseConfig {
	return []DatabaseConfig{
		{
			Host:     getEnvOrDefault("TEST_DB_HOST", "localhost"),
			Port:     getEnvIntOrDefault("TEST_DB_PORT", defaultPostgreSQLPort),
			Database: getEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
			Username: getEnvOrDefault("TEST_DB_USER", "test_user"),
			Password: getEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
			SSLMode:  "disable",
		},
		{
			Host:     getEnvOrDefault("DEV_DB_HOST", "localhost"),
			Port:     getEnvIntOrDefault("DEV_DB_PORT", defaultPostgreSQLPort),
			Database: getEnvOrDefault("DEV_DB_NAME", "scanorama_dev"),
			Username: getEnvOrDefault("DEV_DB_USER", "scanorama_dev"),
			Password: getEnvOrDefault("DEV_DB_PASSWORD", "dev_password"),
			SSLMode:  "disable",
		},
	}
}

// IsDatabaseAvailable checks if a database is available and accessible.
func IsDatabaseAvailable(config *DatabaseConfig) bool {
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		config.Host, config.Port, config.Username, config.Password, config.Database, config.SSLMode)

	sqlDB, err := sql.Open("postgres", dsn)
	if err != nil {
		return false
	}
	defer func() { _ = sqlDB.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), dbConnectionTimeout)
	defer cancel()

	err = sqlDB.PingContext(ctx)
	return err == nil
}

// GetAvailableDatabase returns the first available database from the test configurations.
func GetAvailableDatabase() (*DatabaseConfig, error) {
	configs := GetTestDatabaseConfigs()

	for _, config := range configs {
		if IsDatabaseAvailable(&config) {
			return &config, nil
		}
	}

	return nil, fmt.Errorf("no available database found in test configurations")
}

// ConnectToTestDatabase attempts to connect to an available test database.
func ConnectToTestDatabase(ctx context.Context) (*db.DB, *DatabaseConfig, error) {
	configs := GetTestDatabaseConfigs()

	for _, config := range configs {
		dbConfig := &db.Config{
			Host:            config.Host,
			Port:            config.Port,
			Database:        config.Database,
			Username:        config.Username,
			Password:        config.Password,
			SSLMode:         config.SSLMode,
			MaxOpenConns:    5,
			MaxIdleConns:    2,
			ConnMaxLifetime: time.Minute,
			ConnMaxIdleTime: time.Minute,
		}

		database, err := db.ConnectAndMigrate(ctx, dbConfig)
		if err == nil {
			return database, &config, nil
		}
	}

	return nil, nil, fmt.Errorf("failed to connect to any test database")
}

// getEnvOrDefault gets environment variable or returns default value.
func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvIntOrDefault gets environment variable as int or returns default value.
func getEnvIntOrDefault(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intValue, err := strconv.Atoi(value); err == nil {
			return intValue
		}
	}
	return defaultValue
}
