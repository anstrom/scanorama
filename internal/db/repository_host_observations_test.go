package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestGetHostObservations(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	host := uuid.New()
	query := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("WITH sightings AS").WithArgs(host, 10, 20)
	}
	query().WillReturnRows(sqlmock.NewRows([]string{"history"}).AddRow(`{"data":[],"total":5}`))
	history, err := repo.GetHostObservations(ctx, host, 20, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(5), history.Total)
	assert.Equal(t, []HostObservation{}, history.Data)
	assert.Nil(t, history.FirstDiscoveredBy)
	query().WillReturnError(sql.ErrNoRows)
	_, err = repo.GetHostObservations(ctx, host, 20, 10)
	assert.True(t, apierrors.IsNotFound(err))
	query().WillReturnError(sql.ErrConnDone)
	_, err = repo.GetHostObservations(ctx, host, 20, 10)
	require.Error(t, err)
	assert.False(t, apierrors.IsNotFound(err))
	query().WillReturnRows(sqlmock.NewRows([]string{"history"}).AddRow("malformed"))
	_, err = repo.GetHostObservations(ctx, host, 20, 10)
	require.ErrorContains(t, err, "decode host observations")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordServerScans(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	run := uuid.New()
	input := []ServerScanSighting{{HostID: uuid.New(), ObservedIP: "192.0.2.1", ObservedAt: time.Now()}}
	require.NoError(t, repo.RecordServerScans(ctx, run, nil))
	require.NoError(t, repo.RecordServerScans(ctx, uuid.Nil, input))
	mock.ExpectExec("INSERT INTO host_observations").WithArgs(run, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.RecordServerScans(ctx, run, input))
	mock.ExpectExec("INSERT INTO host_observations").WithArgs(run, sqlmock.AnyArg()).WillReturnError(sql.ErrConnDone)
	require.Error(t, repo.RecordServerScans(ctx, run, input))
	input[0].ObservedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	require.ErrorContains(t, repo.RecordServerScans(ctx, run, input), "encode scan observations")
	require.NoError(t, mock.ExpectationsWereMet())
}
