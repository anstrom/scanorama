package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSmartScanRepoMockDB(t *testing.T) (*DB, sqlmock.Sqlmock) {
	t.Helper()
	rawDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })
	return &DB{DB: sqlx.NewDb(rawDB, "sqlmock")}, mock
}

func TestSmartScanRepository_HostFullTCPTiming_Success(t *testing.T) {
	database, mock := newSmartScanRepoMockDB(t)
	repo := NewSmartScanRepository(database)
	hostID := uuid.New()

	mock.ExpectQuery(`SELECT port_count, duration_ms, ms_per_port, slow\s+FROM latest_host_scan_timing`).
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"port_count", "duration_ms", "ms_per_port", "slow"}).
			AddRow(100, 450, 4.5, false))
	mock.ExpectQuery(`SELECT\s+COUNT\(\*\) FILTER \(WHERE state = 'open'\)`).
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"open_count", "closed_count", "filtered_count"}).
			AddRow(3, 95, 2))

	got, err := repo.HostFullTCPTiming(context.Background(), hostID)
	require.NoError(t, err)
	assert.True(t, got.HasTiming)
	assert.False(t, got.Slow)
	assert.Equal(t, 100, got.PortCount)
	assert.Equal(t, 450, got.DurationMs)
	assert.InDelta(t, 4.5, got.MsPerPort, 0.001)
	assert.Equal(t, 3, got.OpenCount)
	assert.Equal(t, 95, got.ClosedCount)
	assert.Equal(t, 2, got.FilteredCount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_HostFullTCPTiming_NoRows(t *testing.T) {
	database, mock := newSmartScanRepoMockDB(t)
	repo := NewSmartScanRepository(database)
	hostID := uuid.New()

	mock.ExpectQuery(`FROM latest_host_scan_timing`).
		WithArgs(hostID).
		WillReturnError(sql.ErrNoRows)

	got, err := repo.HostFullTCPTiming(context.Background(), hostID)
	require.NoError(t, err)
	assert.False(t, got.HasTiming)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_HostFullTCPTiming_NullPortCountTreatedAsMissing(t *testing.T) {
	database, mock := newSmartScanRepoMockDB(t)
	repo := NewSmartScanRepository(database)
	hostID := uuid.New()

	mock.ExpectQuery(`FROM latest_host_scan_timing`).
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"port_count", "duration_ms", "ms_per_port", "slow"}).
			AddRow(nil, nil, nil, nil))

	got, err := repo.HostFullTCPTiming(context.Background(), hostID)
	require.NoError(t, err)
	assert.False(t, got.HasTiming)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_HostFullTCPTiming_QueryError(t *testing.T) {
	database, mock := newSmartScanRepoMockDB(t)
	repo := NewSmartScanRepository(database)
	hostID := uuid.New()

	mock.ExpectQuery(`FROM latest_host_scan_timing`).
		WithArgs(hostID).
		WillReturnError(errors.New("db down"))

	_, err := repo.HostFullTCPTiming(context.Background(), hostID)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
