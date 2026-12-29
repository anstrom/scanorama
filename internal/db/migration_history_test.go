package db

import (
	"context"
	"embed"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/jmoiron/sqlx"
)

// The pre-release history remains here for regeneration and regression
// tests only. The server embeds only migrations/*.sql.
//
//go:embed *.sql
var migrationFiles embed.FS

type historyMigrator struct{ *Migrator }

func newHistoryMigrator(db *sqlx.DB) *historyMigrator {
	return &historyMigrator{&Migrator{
		db: db, files: migrationFiles, steps: migrationSteps,
		recordSQL: "INSERT INTO schema_migrations (name, checksum) VALUES ($1, $2)",
	}}
}

func (m *historyMigrator) Up(ctx context.Context) error {
	return m.withMigrationLock(ctx, func(conn *sqlx.Conn) error { return m.up(ctx, conn) })
}

// migrationSteps are the steps by the name of their migration.
var migrationSteps = map[string]migrationStep{
	"084_normalize_host_tags": normalizeStoredHostTags,
}

// ensureMigrationsTable creates the migrations tracking table if it doesn't exist.
func (m *historyMigrator) ensureMigrationsTable(ctx context.Context, conn migrationConn) error {
	query := `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			id SERIAL PRIMARY KEY,
			name VARCHAR(255) NOT NULL UNIQUE,
			applied_at TIMESTAMPTZ DEFAULT NOW(),
			checksum VARCHAR(64) NOT NULL
		)`

	_, err := conn.ExecContext(ctx, query)
	if err != nil {
		return fmt.Errorf("failed to create migrations table: %w", err)
	}

	return nil
}

// getAppliedMigrations returns a list of already applied migrations.
func (m *historyMigrator) getAppliedMigrations(ctx context.Context, conn migrationConn) (map[string]Migration, error) {
	var migrations []Migration
	query := `SELECT id, name, applied_at, checksum FROM schema_migrations ORDER BY id`

	err := conn.SelectContext(ctx, &migrations, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get applied migrations: %w", err)
	}

	applied := make(map[string]Migration)
	for _, migration := range migrations {
		applied[migration.Name] = migration
	}

	// The preview shipped as 095 before service scan timing took that number.
	// Treat the identical migration as applied without replaying its backfill.
	const current = "096_product_identity"
	_, recorded := applied[current]
	if preview, ok := applied["095_product_identity"]; ok && !recorded {
		content, err := migrationFiles.ReadFile(current + ".sql")
		if err != nil {
			return nil, fmt.Errorf("read product identity migration: %w", err)
		}
		if preview.Checksum == m.calculateChecksum(string(content)) {
			preview.Name = current
			applied[current] = preview
		}
	}

	return applied, nil
}

func (m *historyMigrator) up(ctx context.Context, conn migrationConn) error {
	// Ensure migrations table exists
	if err := m.ensureMigrationsTable(ctx, conn); err != nil {
		return err
	}

	// Get applied migrations
	applied, err := m.getAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}

	// Get migration files
	files, err := m.getMigrationFiles()
	if err != nil {
		return err
	}

	// Execute pending migrations
	for _, file := range files {
		migrationName := strings.TrimSuffix(filepath.Base(file), ".sql")

		if _, exists := applied[migrationName]; exists {
			slog.Debug("migration already applied, skipping", "migration", migrationName)
			continue
		}

		slog.Info("applying migration", "migration", migrationName)
		if err := m.executeMigration(ctx, conn, file); err != nil {
			return fmt.Errorf("migration %s failed: %w", migrationName, err)
		}
		slog.Info("migration applied", "migration", migrationName)
	}

	return nil
}
