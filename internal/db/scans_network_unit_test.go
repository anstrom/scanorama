package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanJobRepository_FindContainingNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	want := uuid.New()
	mock.ExpectQuery("SELECT id FROM networks WHERE \\$1::inet <<= cidr ORDER BY masklen\\(cidr\\) DESC LIMIT 1").
		WithArgs("10.0.0.5").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(want.String()))

	got, err := NewScanJobRepository(database).FindContainingNetwork(context.Background(), "10.0.0.5")

	require.NoError(t, err)
	assert.Equal(t, want, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// No registered network contains the target: that is not an error.
func TestScanJobRepository_FindContainingNetwork_NoMatch(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT id FROM networks").WillReturnError(sql.ErrNoRows)

	got, err := NewScanJobRepository(database).FindContainingNetwork(context.Background(), "192.0.2.1")

	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanJobRepository_FindContainingNetwork_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("connection reset")
	mock.ExpectQuery("SELECT id FROM networks").WillReturnError(dbErr)

	got, err := NewScanJobRepository(database).FindContainingNetwork(context.Background(), "10.0.0.5")

	require.ErrorIs(t, err, dbErr)
	assert.Contains(t, err.Error(), `"10.0.0.5"`)
	assert.Equal(t, uuid.Nil, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanJobRepository_UpdateStats(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	stats := JSONB(`{"hosts_up": 3}`)
	mock.ExpectExec("UPDATE scan_jobs SET scan_stats = \\$1 WHERE id = \\$2").
		WithArgs(stats, id).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, NewScanJobRepository(database).UpdateStats(context.Background(), id, stats))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanJobRepository_UpdateStats_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("deadlock detected")
	mock.ExpectExec("UPDATE scan_jobs SET scan_stats").WillReturnError(dbErr)

	err := NewScanJobRepository(database).UpdateStats(context.Background(), uuid.New(), JSONB(`{}`))

	require.ErrorIs(t, err, dbErr)
	require.NoError(t, mock.ExpectationsWereMet())
}
