package db

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func expectBaseline(mock sqlmock.Sqlmock, m *Migrator) {
	const fixture = "SELECT 'fixture applied';"
	m.files = fstest.MapFS{
		baselineFile:              {Data: []byte(fixture)},
		"002_fixture_pending.sql": {Data: []byte("SELECT 'fixture pending';")},
	}
	inspected := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"kind", "schema", "name", "from_extension"}).
			AddRow("r", "public", "schema_migrations", false)
	}
	relations := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"object"}).AddRow(ledgerRelation)
	}
	expectServerVersion(mock, testPGVersionNum, "15.20")
	mock.ExpectQuery(inspectSQL).WillReturnRows(inspected())
	mock.ExpectQuery(historySQL).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "applied_at", "checksum"}).
		AddRow(1, "001_baseline", time.Now(), m.calculateChecksum(fixture)))
	mock.ExpectQuery("SELECT unnest").WillReturnRows(relations())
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

func TestMigratorUp_LogsProgressAndLeavesStdoutAlone(t *testing.T) {
	m, mock := newMockMigrator(t)

	// Another session holds the lock and only the second migration is pending.
	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(false))
	mock.ExpectExec(lockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))
	expectBaseline(mock, m)
	mock.ExpectBegin()
	mock.ExpectExec("SET LOCAL search_path = public").WillReturnResult(sqlmock.NewResult(0, 0))
	relRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"kind", "schema", "name"}).AddRow("r", "public", "schema_migrations")
	}
	mock.ExpectQuery(relationObjSQL).WillReturnRows(relRows())
	// The migration's own SQL, then the post-migration snapshot and record row.
	mock.ExpectExec("fixture pending").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(relationObjSQL).WillReturnRows(relRows())
	mock.ExpectExec("INSERT INTO public.schema_migrations").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	logged, stdout := captureLogAndStdout(t, func() {
		require.NoError(t, m.Up(context.Background()))
	})

	assert.NoError(t, mock.ExpectationsWereMet())
	assert.Empty(t, stdout)
	assert.Contains(t, logged, `level=INFO msg="waiting for migration lock held by another session"`)
	assert.Contains(t, logged, `level=DEBUG msg="migration already applied, skipping" migration=001_baseline`)
	assert.Contains(t, logged, `level=INFO msg="applying migration" migration=002_fixture_pending`)
	assert.Contains(t, logged, `level=INFO msg="migration applied" migration=002_fixture_pending`)
}

func TestMigratorStatus_WritesTableToStdout(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	expectBaseline(mock, m)
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	logged, stdout := captureLogAndStdout(t, func() {
		require.NoError(t, m.Status(context.Background()))
	})

	assert.NoError(t, mock.ExpectationsWereMet())
	assert.Contains(t, stdout, "Migration Status:")
	assert.Contains(t, stdout, "✓ 001_baseline (applied at ")
	assert.Contains(t, stdout, "✗ 002_fixture_pending (pending)")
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
