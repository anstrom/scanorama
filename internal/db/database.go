// Package db provides database connectivity and data models for scanorama.
// It handles database migrations, host management, scan results storage,
// and provides the core data access layer for the application.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	dbErrConnectionError = "Database connection error"
	dbErrCanceled        = "Database operation was canceled"
	dbDefaultHost        = "localhost"
	dbDefaultSSLMode     = "disable"
)

// pgErrMapping holds the sanitized error code and message for a PostgreSQL error code.
type pgErrMapping struct {
	code    errors.ErrorCode
	message string
}

// pgErrorCodeMap maps PostgreSQL error codes to sanitized error info.
var pgErrorCodeMap = map[pqerror.Code]pgErrMapping{
	// unique_violation
	pqerror.UniqueViolation: {errors.CodeConflict, "Resource already exists"},
	// foreign_key_violation
	pqerror.ForeignKeyViolation: {errors.CodeValidation, "Referenced resource does not exist"},
	// not_null_violation
	pqerror.NotNullViolation: {errors.CodeValidation, "Required field is missing"},
	// check_violation
	pqerror.CheckViolation: {errors.CodeValidation, "Data validation failed"},
	// string_data_right_truncation: a value longer than its VARCHAR column
	pqerror.StringDataRightTruncation: {errors.CodeValidation, "Value too long"},
	// invalid_text_representation: a value the column type can't parse, such as
	// a cidr with host bits (10.0.0.5/24) or a malformed inet or uuid
	pqerror.InvalidTextRepresentation: {errors.CodeValidation, "Invalid value"},
	// query_canceled
	pqerror.QueryCanceled: {errors.CodeCanceled, dbErrCanceled},
	// admin_shutdown
	pqerror.AdminShutdown: {errors.CodeDatabaseConnection, "Database connection lost"},
	// connection_exception
	pqerror.ConnectionException: {errors.CodeDatabaseConnection, dbErrConnectionError},
	// connection_does_not_exist
	pqerror.ConnectionDoesNotExist: {errors.CodeDatabaseConnection, dbErrConnectionError},
	// connection_failure
	pqerror.ConnectionFailure: {errors.CodeDatabaseConnection, dbErrConnectionError},
}

// userCancelMessage is how PostgreSQL words a query canceled on request. A
// statement timeout has the same SQLSTATE, so only the message tells them apart.
const userCancelMessage = "canceling statement due to user request"

// IsCanceled reports whether err comes from a canceled context or a query
// canceled on request, whether or not sanitizeDBError has seen it. A statement
// timeout is a failure, not a cancel. A server that translates its messages
// (lc_messages) is not recognized, so its cancels count as failures.
func IsCanceled(err error) bool {
	if pqErr := pq.As(err); pqErr != nil {
		return pqErr.Code == pqerror.QueryCanceled && pqErr.Message == userCancelMessage
	}
	return errors.IsCode(err, errors.CodeCanceled) || stderrors.Is(err, context.Canceled)
}

// sanitizeDBError converts raw database errors into safe, sanitized errors
// that don't expose internal SQL details or credentials to API clients.
// The original error is preserved in the Cause field for internal debugging.
func sanitizeDBError(operation string, err error) error {
	if err == nil {
		return nil
	}

	// Handle specific known database errors.
	if err == sql.ErrNoRows {
		dbErr := errors.NewDatabaseError(errors.CodeNotFound, "Resource not found")
		dbErr.Operation = operation
		dbErr.Cause = err
		return dbErr
	}

	// The caller gave up before the driver got an SQLSTATE to report.
	if stderrors.Is(err, context.Canceled) {
		dbErr := errors.NewDatabaseError(errors.CodeCanceled, dbErrCanceled)
		dbErr.Operation = operation
		dbErr.Cause = err
		return dbErr
	}

	// Check for PostgreSQL-specific errors.
	if pqErr := pq.As(err); pqErr != nil {
		var dbErr *errors.DatabaseError
		if mapping, found := pgErrorCodeMap[pqErr.Code]; found {
			dbErr = errors.NewDatabaseError(mapping.code, mapping.message)
		} else {
			// Unknown PostgreSQL error - use generic sanitized error.
			msg := fmt.Sprintf("Database operation failed: %s", operation)
			dbErr = errors.NewDatabaseError(errors.CodeDatabaseQuery, msg)
		}
		// Preserve original error for internal logging.
		dbErr.Operation = operation
		dbErr.Cause = err
		return dbErr
	}

	// For all other errors, return a generic sanitized error without details.
	dbErr := errors.NewDatabaseError(errors.CodeDatabaseQuery, fmt.Sprintf("Database operation failed: %s", operation))
	dbErr.Operation = operation
	// Store the original error as Cause for internal logging, but it won't be exposed to API.
	dbErr.Cause = err
	return dbErr
}

const (
	// Default database configuration values.
	defaultPostgresPort    = 5432
	defaultMaxOpenConns    = 25
	defaultMaxIdleConns    = 5
	defaultConnMaxLifetime = 5
	defaultConnMaxIdleTime = 5
)

// DB wraps sqlx.DB with additional functionality.
type DB struct {
	*sqlx.DB
	observationMaxAge time.Duration
	identityCatalog   func(context.Context) (SupportCatalog, error)
}

// WithIdentityCatalog binds inventory readers to the same active rules as host details.
func (db *DB) WithIdentityCatalog(load func(context.Context) (SupportCatalog, error)) *DB {
	if db == nil {
		return nil
	}
	view := *db
	view.identityCatalog = load
	return &view
}

// WithObservationMaxAge shares the connection pool while binding repositories
// to one server configuration. Reloads leave in-flight scans on their own policy.
func (db *DB) WithObservationMaxAge(age time.Duration) *DB {
	if db == nil || age == db.observationMaxAge {
		return db
	}
	view := *db
	view.observationMaxAge = age
	return &view
}

// Config holds database configuration.
type Config struct {
	Host            string        `yaml:"host" json:"host"`
	Port            int           `yaml:"port" json:"port"`
	Database        string        `yaml:"database" json:"database"`
	Username        string        `yaml:"username" json:"username"`
	Password        string        `yaml:"password" json:"password"`
	SSLMode         string        `yaml:"ssl_mode" json:"ssl_mode"`
	MaxOpenConns    int           `yaml:"max_open_conns" json:"max_open_conns"`
	MaxIdleConns    int           `yaml:"max_idle_conns" json:"max_idle_conns"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime" json:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration `yaml:"conn_max_idle_time" json:"conn_max_idle_time"`
}

// DefaultConfig returns the default database configuration.
// Database name, username, and password must be explicitly configured.
func DefaultConfig() Config {
	return Config{
		Host:            dbDefaultHost,
		Port:            defaultPostgresPort,
		Database:        "", // Must be configured.
		Username:        "", // Must be configured.
		Password:        "", // Must be configured.
		SSLMode:         dbDefaultSSLMode,
		MaxOpenConns:    defaultMaxOpenConns,
		MaxIdleConns:    defaultMaxIdleConns,
		ConnMaxLifetime: defaultConnMaxLifetime * time.Minute,
		ConnMaxIdleTime: defaultConnMaxIdleTime * time.Minute,
	}
}

// dsn builds the lib/pq connection string. Never log it: it holds the password.
// Pin search_path to public so role- or database-level search_path overrides
// never redirect application queries away from Scanorama's schema.
func (config *Config) dsn() string {
	return fmt.Sprintf(
		"host=%s port=%d dbname=%s user=%s password=%s sslmode=%s search_path=public",
		quoteDSNValue(config.Host), config.Port, quoteDSNValue(config.Database),
		quoteDSNValue(config.Username), quoteDSNValue(config.Password), quoteDSNValue(config.SSLMode),
	)
}

// dsnEscaper escapes the two characters that are special inside a quoted value.
var dsnEscaper = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// quoteDSNValue quotes a connection string value. Unquoted, a space ends the
// value, a backslash is dropped and an empty value takes the next pair.
func quoteDSNValue(value string) string {
	return "'" + dsnEscaper.Replace(value) + "'"
}

// Connect establishes a connection to PostgreSQL.
// Returns sanitized errors that don't leak credentials or DSN details.
func Connect(ctx context.Context, config *Config) (*DB, error) {
	db, err := sqlx.ConnectContext(ctx, "postgres", config.dsn())
	if err != nil {
		// Return sanitized error without DSN to prevent credential leakage in logs.
		return nil, errors.ErrDatabaseConnection(err)
	}

	// Configure connection pool.
	db.SetMaxOpenConns(config.MaxOpenConns)
	db.SetMaxIdleConns(config.MaxIdleConns)
	db.SetConnMaxLifetime(config.ConnMaxLifetime)
	db.SetConnMaxIdleTime(config.ConnMaxIdleTime)

	// Test connection.
	if err := db.PingContext(ctx); err != nil {
		// Close the connection before returning error.
		if closeErr := db.Close(); closeErr != nil {
			// Don't log raw error - it might contain connection details.
			slog.Warn("failed to close database connection after ping failure")
		}
		return nil, errors.WrapDatabaseError(errors.CodeDatabaseConnection, "Failed to verify database connection", err)
	}

	// Log success without credentials - only safe connection details.
	slog.Info("connected to database", "host", config.Host, "port", config.Port, "database", config.Database)
	return &DB{DB: db}, nil
}

// filterCondition represents a single filter condition.
type filterCondition struct {
	column string
	value  interface{}
}

// buildWhereClause creates a WHERE clause and args from a slice of conditions.
func buildWhereClause(conditions []filterCondition) (whereClause string, args []interface{}) {
	if len(conditions) == 0 {
		return "", nil
	}

	clauses := make([]string, 0, len(conditions))
	for i, condition := range conditions {
		clauses = append(clauses, fmt.Sprintf("%s = $%d", condition.column, i+1))
		args = append(args, condition.value)
	}

	return "WHERE " + strings.Join(clauses, " AND "), args
}

// Close closes the database connection.
func (db *DB) Close() error {
	return db.DB.Close()
}

// Ping tests the database connection.
func (db *DB) Ping(ctx context.Context) error {
	return db.PingContext(ctx)
}

// BeginTx starts a new transaction.
func (db *DB) BeginTx(ctx context.Context) (*sqlx.Tx, error) {
	return db.BeginTxx(ctx, nil)
}
