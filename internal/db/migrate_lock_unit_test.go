package db

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	tryLockSQL    = regexp.QuoteMeta("SELECT pg_try_advisory_lock($1)")
	lockSQL       = regexp.QuoteMeta("SELECT pg_advisory_lock($1)")
	unlockSQL     = regexp.QuoteMeta("SELECT pg_advisory_unlock($1)")
	createMigsSQL = regexp.QuoteMeta("CREATE TABLE IF NOT EXISTS schema_migrations")
	selectMigsSQL = regexp.QuoteMeta("SELECT id, name, applied_at, checksum FROM schema_migrations")
)

func newMockMigrator(t *testing.T) (*Migrator, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return NewMigrator(sqlx.NewDb(sqlDB, "sqlmock")), mock
}

func expectStatusQueries(mock sqlmock.Sqlmock) {
	mock.ExpectExec(createMigsSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(selectMigsSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "applied_at", "checksum"}))
}

func TestMigratorStatus_TakesAndReleasesLock(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	expectStatusQueries(mock)
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, m.Status(context.Background()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMigratorStatus_BlocksWhenLockIsHeld(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(false))
	mock.ExpectExec(lockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))
	expectStatusQueries(mock)
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, m.Status(context.Background()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMigratorStatus_LockErrorSkipsWork(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).WillReturnError(errors.New("connection reset"))

	err := m.Status(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to acquire migration lock")
	assert.NoError(t, mock.ExpectationsWereMet(), "no migration statement may run without the lock")
}

func TestMigratorStatus_UnlockErrorIsReported(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	expectStatusQueries(mock)
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnError(errors.New("connection reset"))

	err := m.Status(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to release migration lock")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMigratorStatus_UnlockErrorKeepsWorkError(t *testing.T) {
	m, mock := newMockMigrator(t)

	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	mock.ExpectExec(createMigsSQL).WillReturnError(errors.New("permission denied"))
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnError(errors.New("connection reset"))

	err := m.Status(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create migrations table")
	assert.Contains(t, err.Error(), "failed to release migration lock")
	assert.NoError(t, mock.ExpectationsWereMet())
}
