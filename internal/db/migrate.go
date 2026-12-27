package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

//go:embed *.sql
var migrationFiles embed.FS

// Migration represents a database migration.
type Migration struct {
	ID        int       `db:"id"`
	Name      string    `db:"name"`
	AppliedAt time.Time `db:"applied_at"`
	Checksum  string    `db:"checksum"`
}

// Migrator handles database migrations.
type Migrator struct {
	db *sqlx.DB
}

// migrationLockKey is the pg_advisory_lock key that serializes migration runs
// across processes sharing one database. The value is arbitrary but fixed;
// it spells "scanmigr" in ASCII.
const migrationLockKey int64 = 0x7363616e6d696772

// migrationUnlockTimeout bounds the advisory-unlock call made after a run.
const migrationUnlockTimeout = 10 * time.Second

// migrationConn is the subset of *sqlx.DB / *sqlx.Conn the migrator needs.
// Up, Status and Reset pass a pinned *sqlx.Conn so every statement runs on the
// backend that holds the advisory lock.
type migrationConn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
	BeginTxx(ctx context.Context, opts *sql.TxOptions) (*sqlx.Tx, error)
}

// NewMigrator creates a new migrator instance.
func NewMigrator(db *sqlx.DB) *Migrator {
	return &Migrator{db: db}
}

// ensureMigrationsTable creates the migrations tracking table if it doesn't exist.
func (m *Migrator) ensureMigrationsTable(ctx context.Context, conn migrationConn) error {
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
func (m *Migrator) getAppliedMigrations(ctx context.Context, conn migrationConn) (map[string]Migration, error) {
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

// getMigrationFiles returns a sorted list of migration files.
func (m *Migrator) getMigrationFiles() ([]string, error) {
	var files []string

	err := fs.WalkDir(migrationFiles, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		if strings.HasSuffix(path, ".sql") {
			files = append(files, path)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read migration files: %w", err)
	}

	sort.Strings(files)
	return files, nil
}

// calculateChecksum calculates a SHA-256 checksum for migration content.
func (m *Migrator) calculateChecksum(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// needsGoStep marks a migration file that does only part of the work: it must
// not be applied without its entry in migrationSteps.
const needsGoStep = "-- needs-go-step:"

// migrationStep changes stored data in the transaction of its migration, after
// the SQL file. The migrator calls report, which logs what changed, once the
// transaction is committed.
type migrationStep func(ctx context.Context, tx *sqlx.Tx) (report func(), err error)

// migrationSteps are the steps by the name of their migration.
var migrationSteps = map[string]migrationStep{
	"084_normalize_host_tags": normalizeStoredHostTags,
}

// executeMigration executes a single migration file and its step, if it has
// one, and records them. All of it is one transaction: a migration that fails
// or is interrupted changes nothing and runs again on the next start.
func (m *Migrator) executeMigration(ctx context.Context, conn migrationConn, filename string) error {
	content, err := migrationFiles.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("failed to read migration file %s: %w", filename, err)
	}

	contentStr := string(content)
	checksum := m.calculateChecksum(contentStr)

	migrationName := strings.TrimSuffix(filepath.Base(filename), ".sql")
	step := migrationSteps[migrationName]
	if step == nil && strings.Contains(contentStr, needsGoStep) {
		return fmt.Errorf("migration %s has no Go step registered", filename)
	}

	// Start transaction. A database can default to a stricter isolation level,
	// where every statement sees the data as of the first one: a migration that
	// waits for a lock would then not see what was committed meanwhile.
	tx, err := conn.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Execute the migration
	_, err = tx.ExecContext(ctx, contentStr)
	if err != nil {
		return fmt.Errorf("failed to execute migration %s: %w", filename, err)
	}

	report := func() {}
	if step != nil {
		if report, err = step(ctx, tx); err != nil {
			return fmt.Errorf("failed to execute the step of migration %s: %w", filename, err)
		}
	}

	// Record the migration
	insertQuery := `
		INSERT INTO schema_migrations (name, checksum)
		VALUES ($1, $2)`

	_, err = tx.ExecContext(ctx, insertQuery, migrationName, checksum)
	if err != nil {
		return fmt.Errorf("failed to record migration %s: %w", filename, err)
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit migration %s: %w", filename, err)
	}
	report()

	return nil
}

// withMigrationLock pins one connection, takes the session-level migration
// advisory lock on it and runs fn with that connection. Concurrent callers —
// in this process or another — block until the holder finishes, so two
// processes starting against one database never apply the same migration
// twice or race on creating schema_migrations.
func (m *Migrator) withMigrationLock(ctx context.Context, fn func(conn *sqlx.Conn) error) (err error) {
	conn, err := m.db.Connx(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire connection for migrations: %w", err)
	}

	if err := acquireMigrationLock(ctx, conn); err != nil {
		// The lock state is unknown (e.g. ctx canceled mid-wait); drop the
		// connection rather than return it to the pool.
		discardConn(conn)
		return fmt.Errorf("failed to acquire migration lock: %w", err)
	}

	defer func() {
		// Unlock even if ctx is done: a pooled connection that still holds the
		// lock would block every future migration run. Bound the call so a
		// dead connection cannot hang the caller; on timeout the connection
		// is discarded, which releases the lock server-side.
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrationUnlockTimeout)
		defer cancel()
		_, unlockErr := conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", migrationLockKey)
		if unlockErr != nil {
			discardConn(conn)
			err = errors.Join(err, fmt.Errorf("failed to release migration lock: %w", unlockErr))
			return
		}
		_ = conn.Close()
	}()

	return fn(conn)
}

// acquireMigrationLock takes the migration advisory lock on conn. It tries
// without blocking first so that a wait behind another session is logged
// instead of looking like a silent hang at startup.
func acquireMigrationLock(ctx context.Context, conn *sqlx.Conn) error {
	var acquired bool
	if err := conn.GetContext(ctx, &acquired, "SELECT pg_try_advisory_lock($1)", migrationLockKey); err != nil {
		return err
	}
	if acquired {
		return nil
	}
	slog.Info("waiting for migration lock held by another session")
	_, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey)
	return err
}

// discardConn closes conn's underlying driver connection instead of returning
// it to the pool, which also releases any session-level locks it holds.
func discardConn(conn *sqlx.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

// Up runs all pending migrations. It holds the migration advisory lock for the
// whole run, so concurrent callers apply each migration exactly once.
func (m *Migrator) Up(ctx context.Context) error {
	return m.withMigrationLock(ctx, func(conn *sqlx.Conn) error {
		return m.up(ctx, conn)
	})
}

func (m *Migrator) up(ctx context.Context, conn migrationConn) error {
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

// Status shows the current migration status.
func (m *Migrator) Status(ctx context.Context) error {
	var applied map[string]Migration
	err := m.withMigrationLock(ctx, func(conn *sqlx.Conn) error {
		if err := m.ensureMigrationsTable(ctx, conn); err != nil {
			return err
		}
		var err error
		applied, err = m.getAppliedMigrations(ctx, conn)
		return err
	})
	if err != nil {
		return err
	}

	// Get migration files
	files, err := m.getMigrationFiles()
	if err != nil {
		return err
	}

	fmt.Println("Migration Status:")
	fmt.Println("=================")

	for _, file := range files {
		migrationName := strings.TrimSuffix(filepath.Base(file), ".sql")

		if migration, exists := applied[migrationName]; exists {
			fmt.Printf("✓ %s (applied at %s)\n", migrationName, migration.AppliedAt.Format("2006-01-02 15:04:05"))
		} else {
			fmt.Printf("✗ %s (pending)\n", migrationName)
		}
	}

	return nil
}

// Reset drops all tables and re-runs migrations (USE WITH CAUTION).
func (m *Migrator) Reset(ctx context.Context) error {
	fmt.Println("WARNING: This will drop all tables and data!")
	fmt.Println("This operation cannot be undone.")

	// Hold the lock across drop and re-migrate so no other migrator runs
	// against a half-dropped schema.
	return m.withMigrationLock(ctx, func(conn *sqlx.Conn) error {
		if err := dropPublicSchemaObjects(ctx, conn); err != nil {
			return err
		}
		fmt.Println("All tables dropped successfully")
		return m.up(ctx, conn)
	})
}

// dropPublicSchemaObjects drops all user-defined objects in the public schema
// dynamically so Reset stays correct as new migrations add tables, views, or
// types.
func dropPublicSchemaObjects(ctx context.Context, conn migrationConn) error {
	tx, err := conn.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		DO $$
		DECLARE r TEXT;
		BEGIN
			FOR r IN
				SELECT quote_ident(tablename)
				FROM pg_tables
				WHERE schemaname = 'public'
			LOOP
				EXECUTE 'DROP TABLE IF EXISTS ' || r || ' CASCADE';
			END LOOP;
			FOR r IN
				SELECT quote_ident(matviewname)
				FROM pg_matviews
				WHERE schemaname = 'public'
			LOOP
				EXECUTE 'DROP MATERIALIZED VIEW IF EXISTS ' || r || ' CASCADE';
			END LOOP;
			FOR r IN
				SELECT quote_ident(viewname)
				FROM pg_views
				WHERE schemaname = 'public'
			LOOP
				EXECUTE 'DROP VIEW IF EXISTS ' || r || ' CASCADE';
			END LOOP;
			FOR r IN
				SELECT quote_ident(t.typname)
				FROM pg_type t
				JOIN pg_namespace n ON t.typnamespace = n.oid
				WHERE n.nspname = 'public'
				AND t.typtype = 'e'
			LOOP
				EXECUTE 'DROP TYPE IF EXISTS ' || r || ' CASCADE';
			END LOOP;
		END $$;
	`)
	if err != nil {
		return fmt.Errorf("failed to drop schema objects: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit reset: %w", err)
	}

	return nil
}

// ConnectAndMigrate is a convenience function to connect to database and run migrations.
func ConnectAndMigrate(ctx context.Context, config *Config) (*DB, error) {
	// Connect to database
	db, err := Connect(ctx, config)
	if err != nil {
		return nil, err
	}

	// Run migrations
	migrator := NewMigrator(db.DB)
	if err := migrator.Up(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migration failed: %w", err)
	}

	return db, nil
}
