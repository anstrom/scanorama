package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrator_RefusesPostgreSQLOlderThan15(t *testing.T) {
	cases := []struct {
		name    string
		num     int
		version string
	}{
		{name: "14.25", num: 140025, version: "14.25 (Ubuntu 14.25-1.pgdg24.04+1)"},
		{name: "14.99 boundary", num: 149999, version: "14.99"},
		{name: "13.16", num: 130016, version: "13.16"},
	}

	for _, tc := range cases {
		t.Run("Up_"+tc.name, func(t *testing.T) {
			m, mock := newMockMigrator(t)
			mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
				WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
			expectServerVersion(mock, tc.num, tc.version)
			mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

			err := m.Up(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.version)
			assert.Contains(t, err.Error(), "PostgreSQL 15 or later")
			assert.Contains(t, err.Error(), "left unchanged")
			assert.NotContains(t, err.Error(), "reinitialize")
			assert.NotContains(t, err.Error(), "back up")
			assert.NoError(t, mock.ExpectationsWereMet(),
				"no DDL or history inspection may run on an unsupported server")
		})

		t.Run("Status_"+tc.name, func(t *testing.T) {
			m, mock := newMockMigrator(t)
			mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
				WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
			expectServerVersion(mock, tc.num, tc.version)
			mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

			err := m.Status(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.version)
			assert.Contains(t, err.Error(), "PostgreSQL 15 or later")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestMigrator_VersionCheckErrorStopsBeforeDDL(t *testing.T) {
	m, mock := newMockMigrator(t)
	mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	mock.ExpectQuery(versionSQL).WillReturnError(errors.New("permission denied"))
	mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

	err := m.Up(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "check PostgreSQL version")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMigrator_AcceptsPostgreSQL15AndNewer(t *testing.T) {
	cases := []struct {
		name    string
		num     int
		version string
	}{
		{name: "15.0 exact floor", num: 150000, version: "15.0"},
		{name: "15.20", num: 150020, version: "15.20"},
		{name: "18.1", num: 180001, version: "18.1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, mock := newMockMigrator(t)
			mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
				WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
			expectServerVersion(mock, tc.num, tc.version)
			mock.ExpectQuery(inspectSQL).WillReturnRows(
				sqlmock.NewRows([]string{"kind", "schema", "name", "from_extension"}))
			mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

			require.NoError(t, m.Status(context.Background()))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestMigrator_OperationalErrorOnLedgerDoesNotAdviseReinitialize(t *testing.T) {
	cases := []struct {
		name string
		code pqerror.Code
		msg  string
		want string
	}{
		{
			name: "permission denied",
			code: pqerror.InsufficientPrivilege,
			msg:  "permission denied for table schema_migrations",
			want: "permission",
		},
		{
			name: "lock timeout",
			code: pqerror.LockNotAvailable,
			msg:  "canceling statement due to lock timeout",
			want: "retry",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, mock := newMockMigrator(t)
			mock.ExpectQuery(tryLockSQL).WithArgs(migrationLockKey).
				WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
			expectServerVersion(mock, testPGVersionNum, "15.20")
			mock.ExpectQuery(inspectSQL).WillReturnRows(
				sqlmock.NewRows([]string{"kind", "schema", "name", "from_extension"}).
					AddRow("r", "public", "schema_migrations", false))
			mock.ExpectQuery(historySQL).WillReturnError(&pq.Error{Code: tc.code, Message: tc.msg})
			mock.ExpectExec(unlockSQL).WithArgs(migrationLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

			err := m.Up(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), string(tc.code))
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "left unchanged")
			assert.NotContains(t, err.Error(), "reinitialize")
			assert.NotContains(t, err.Error(), "new empty database")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
