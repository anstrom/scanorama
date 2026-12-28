package db

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/log_output/*.sql
var logOutputMigrations embed.FS

// useFixtureMigrations replaces the embedded migrations with two that have no
// Go step, so that a test can run one against a strict mock. A test that calls
// it must not be parallel.
func useFixtureMigrations(t *testing.T) {
	t.Helper()
	orig := migrationFiles
	t.Cleanup(func() { migrationFiles = orig })
	migrationFiles = logOutputMigrations
}

// captureLogAndStdout runs fn and returns what it logged through slog's default
// logger, debug messages included, and what it wrote to stdout.
func captureLogAndStdout(t *testing.T, fn func()) (logged, stdout string) {
	t.Helper()

	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)

	var logs bytes.Buffer
	origStdout, origSlog := os.Stdout, slog.Default()
	writer, flags := log.Writer(), log.Flags()
	restore := func() {
		os.Stdout = origStdout
		slog.SetDefault(origSlog)
		// slog.SetDefault also redirects the standard log package.
		log.SetOutput(writer)
		log.SetFlags(flags)
	}
	t.Cleanup(restore)

	os.Stdout = out
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	fn()
	restore()

	_, err = out.Seek(0, io.SeekStart)
	require.NoError(t, err)
	written, err := io.ReadAll(out)
	require.NoError(t, err)
	require.NoError(t, out.Close())
	return logs.String(), string(written)
}

// migrationNames returns the names of the embedded migrations.
func migrationNames(t *testing.T, m *Migrator) []string {
	t.Helper()
	files, err := m.getMigrationFiles()
	require.NoError(t, err)
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(file), ".sql"))
	}
	return names
}

func appliedRows(names []string) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"id", "name", "applied_at", "checksum"})
	for i, name := range names {
		rows.AddRow(i+1, name, time.Now(), "checksum")
	}
	return rows
}

func TestMigratorUp_LogsProgressAndLeavesStdoutAlone(t *testing.T) {
	useFixtureMigrations(t)
	m, mock := newMockMigrator(t)

	// Another session holds the lock and only the second migration is pending.
	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(false))
	mock.ExpectExec(lockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(createMigsSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(selectMigsSQL).WillReturnRows(appliedRows([]string{"001_fixture_applied"}))
	mock.ExpectBegin()
	// The migration's own SQL, then the row that records it.
	mock.ExpectExec("fixture pending").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO schema_migrations").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	logged, stdout := captureLogAndStdout(t, func() {
		require.NoError(t, m.Up(context.Background()))
	})

	assert.NoError(t, mock.ExpectationsWereMet())
	assert.Empty(t, stdout)
	assert.Contains(t, logged, `level=INFO msg="waiting for migration lock held by another session"`)
	assert.Contains(t, logged, `level=DEBUG msg="migration already applied, skipping" migration=001_fixture_applied`)
	assert.Contains(t, logged, `level=INFO msg="applying migration" migration=002_fixture_pending`)
	assert.Contains(t, logged, `level=INFO msg="migration applied" migration=002_fixture_pending`)
}

func TestMigratorStatus_WritesTableToStdout(t *testing.T) {
	m, mock := newMockMigrator(t)
	names := migrationNames(t, m)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	mock.ExpectExec(createMigsSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(selectMigsSQL).WillReturnRows(appliedRows(names[:1]))
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	logged, stdout := captureLogAndStdout(t, func() {
		require.NoError(t, m.Status(context.Background()))
	})

	assert.NoError(t, mock.ExpectationsWereMet())
	assert.Contains(t, stdout, "Migration Status:")
	assert.Contains(t, stdout, "✓ "+names[0]+" (applied at ")
	assert.Contains(t, stdout, "✗ "+names[len(names)-1]+" (pending)")
	assert.Empty(t, logged)
}

func TestGroupRepository_ListGroups_LogsRowsCloseError(t *testing.T) {
	database, mock := newMockDB(t)
	// A row that does not scan leaves the rows open, so the deferred Close
	// is the one that reports the driver's error.
	mock.ExpectQuery("FROM host_groups").WillReturnRows(
		sqlmock.NewRows([]string{"id"}).AddRow("not enough columns").CloseError(errors.New("close failed")))

	logged, stdout := captureLogAndStdout(t, func() {
		_, err := NewGroupRepository(database).ListGroups(context.Background())
		require.Error(t, err)
	})

	assert.NoError(t, mock.ExpectationsWereMet())
	assert.Empty(t, stdout)
	assert.Contains(t, logged, `level=WARN msg="failed to close rows" error="close failed"`)
}
