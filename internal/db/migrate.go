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
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

//go:embed migrations/*.sql
var releaseFiles embed.FS

// Migration represents a database migration.
type Migration struct {
	ID        int       `db:"id"`
	Name      string    `db:"name"`
	AppliedAt time.Time `db:"applied_at"`
	Checksum  string    `db:"checksum"`
}

// Migrator handles database migrations.
type Migrator struct {
	db             *sqlx.DB
	files          fs.FS
	steps          map[string]migrationStep
	recordSQL      string
	trackRelations bool
}

// migrationLockKey is the pg_advisory_lock key that serializes migration runs
// across processes sharing one database. The value is arbitrary but fixed;
// it spells "scanmigr" in ASCII.
const migrationLockKey int64 = 0x7363616e6d696772

// migrationUnlockTimeout bounds the advisory-unlock call made after a run.
const migrationUnlockTimeout = 10 * time.Second

// migrationConn is the subset of *sqlx.DB / *sqlx.Conn the migrator needs.
// Up and Status pass a pinned *sqlx.Conn so every statement runs on the
// backend that holds the advisory lock.
type migrationConn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
	BeginTxx(ctx context.Context, opts *sql.TxOptions) (*sqlx.Tx, error)
}

// NewMigrator creates a new migrator instance.
func NewMigrator(db *sqlx.DB) *Migrator {
	files, err := fs.Sub(releaseFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return &Migrator{db: db, files: files, recordSQL: recordMigration, trackRelations: true}
}

// getMigrationFiles returns a sorted list of migration files.
func (m *Migrator) getMigrationFiles() ([]string, error) {
	files, err := fs.Glob(m.files, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("read migration files: %w", err)
	}
	for i, file := range files {
		if !strings.HasPrefix(file, fmt.Sprintf("%03d_", i+1)) {
			return nil, fmt.Errorf("expected migration %03d, found %q", i+1, file)
		}
	}
	return files, nil
}

// calculateChecksum calculates a SHA-256 checksum for migration content.
func (m *Migrator) calculateChecksum(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// needsGoStep marks a migration file that does only part of the work: it must
// not be applied without a registered step.
const needsGoStep = "-- needs-go-step:"

// migrationStep changes stored data in the transaction of its migration, after
// the SQL file. The migrator calls report, which logs what changed, once the
// transaction is committed.
type migrationStep func(ctx context.Context, tx *sqlx.Tx) (report func(), err error)

// executeMigration executes a single migration file and its step, if it has
// one, and records them. All of it is one transaction: a migration that fails
// or is interrupted changes nothing and runs again on the next start.
func (m *Migrator) executeMigration(ctx context.Context, conn migrationConn, filename string) error {
	_, err := m.executeMigrationWithInventory(ctx, conn, filename, nil)
	return err
}

func (m *Migrator) executeMigrationWithInventory(
	ctx context.Context, conn migrationConn, filename string, prevOwned []string,
) ([]string, error) {
	content, err := fs.ReadFile(m.files, filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read migration file %s: %w", filename, err)
	}

	contentStr := string(content)
	checksum := m.calculateChecksum(contentStr)

	migrationName := strings.TrimSuffix(filepath.Base(filename), ".sql")
	step := m.steps[migrationName]
	if step == nil && strings.Contains(contentStr, needsGoStep) {
		return nil, fmt.Errorf("migration %s has no Go step registered", filename)
	}

	// Start transaction. A database can default to a stricter isolation level,
	// where every statement sees the data as of the first one: a migration that
	// waits for a lock would then not see what was committed meanwhile.
	tx, err := conn.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Pin search_path inside the migration transaction so unqualified DDL never
	// lands in a role- or database-default schema outside public.
	if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = public"); err != nil {
		return nil, fmt.Errorf("pin migration search_path: %w", err)
	}

	var before []string
	if m.trackRelations {
		var rows []relationRow
		if err := tx.SelectContext(ctx, &rows, relationObjectsSQL); err != nil {
			return nil, fmt.Errorf("snapshot relations before %s: %w", filename, err)
		}
		before = formatRelationRows(rows)
	}

	// Create the ledger in the same transaction as the baseline. A failed
	// first start leaves the database empty and safe to retry.
	if filename == baselineFile {
		if _, err := tx.ExecContext(ctx, createLedger); err != nil {
			return nil, fmt.Errorf("create migration ledger: %w", err)
		}
	}

	// Execute the migration
	_, err = tx.ExecContext(ctx, contentStr)
	if err != nil {
		return nil, fmt.Errorf("failed to execute migration %s: %w", filename, err)
	}

	report := func() {}
	if step != nil {
		if report, err = step(ctx, tx); err != nil {
			return nil, fmt.Errorf("failed to execute the step of migration %s: %w", filename, err)
		}
	}

	nextOwned, err := m.recordAppliedMigration(ctx, tx, filename, migrationName, checksum, prevOwned, before)
	if err != nil {
		return nil, err
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit migration %s: %w", filename, err)
	}
	report()

	return nextOwned, nil
}

func (m *Migrator) recordAppliedMigration(
	ctx context.Context, tx *sqlx.Tx, filename, migrationName, checksum string, prevOwned, before []string,
) ([]string, error) {
	if !m.trackRelations {
		if _, err := tx.ExecContext(ctx, m.recordSQL, migrationName, checksum); err != nil {
			return nil, fmt.Errorf("failed to record migration %s: %w", filename, err)
		}
		return nil, nil
	}
	var afterRows []relationRow
	if err := tx.SelectContext(ctx, &afterRows, relationObjectsSQL); err != nil {
		return nil, fmt.Errorf("snapshot relations after %s: %w", filename, err)
	}
	nextOwned := updateOwnedRelations(prevOwned, before, formatRelationRows(afterRows))
	if _, err := tx.ExecContext(ctx, m.recordSQL, migrationName, checksum, pq.Array(nextOwned)); err != nil {
		return nil, fmt.Errorf("failed to record migration %s: %w", filename, err)
	}
	return nextOwned, nil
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
	files, err := m.getMigrationFiles()
	if err != nil {
		return err
	}
	applied, owned, err := m.checkHistory(ctx, conn, files)
	if err != nil {
		return err
	}
	for i, file := range files {
		name := strings.TrimSuffix(file, ".sql")
		if i < len(applied) {
			slog.Debug("migration already applied, skipping", "migration", name)
			continue
		}
		slog.Info("applying migration", "migration", name)
		owned, err = m.executeMigrationWithInventory(ctx, conn, file, owned)
		if err != nil {
			return fmt.Errorf("migration %s failed: %w", name, err)
		}
		slog.Info("migration applied", "migration", name)
	}
	return nil
}

// CheckCompatible verifies under the migration lock that the database is
// initialized at this release's schema without making any changes.
func (m *Migrator) CheckCompatible(ctx context.Context) error {
	files, err := m.getMigrationFiles()
	if err != nil {
		return err
	}
	return m.withMigrationLock(ctx, func(conn *sqlx.Conn) error {
		applied, _, err := m.checkHistory(ctx, conn, files)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			return fmt.Errorf(
				"database is not initialized (%s has not been applied): start Scanorama to initialize the schema",
				strings.TrimSuffix(baselineFile, ".sql"))
		}
		if len(applied) < len(files) {
			latest := strings.TrimSuffix(files[len(files)-1], ".sql")
			return fmt.Errorf(
				"database has pending migrations (applied %s, latest is %s): start Scanorama to apply them",
				applied[len(applied)-1].Name, latest)
		}
		return nil
	})
}

// Status reads the same validated history as Up, even on an empty database.
func (m *Migrator) Status(ctx context.Context) error {
	files, err := m.getMigrationFiles()
	if err != nil {
		return err
	}
	var applied []Migration
	err = m.withMigrationLock(ctx, func(conn *sqlx.Conn) error {
		var err error
		applied, _, err = m.checkHistory(ctx, conn, files)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Println("Migration Status:")
	fmt.Println("=================")
	for i, file := range files {
		name := strings.TrimSuffix(file, ".sql")
		if i < len(applied) {
			fmt.Printf("✓ %s (applied at %s)\n", name, applied[i].AppliedAt.Format("2006-01-02 15:04:05"))
		} else {
			fmt.Printf("✗ %s (pending)\n", name)
		}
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
