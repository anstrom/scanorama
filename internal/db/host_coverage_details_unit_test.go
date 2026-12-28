package db

import (
	"context"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostCoverageDetails(t *testing.T) {
	database, mock := newMockDB(t)
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	columns := []string{"id", "open", "identified", "guessed", "certificates"}
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN`).WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(ids[0], 5, 3, 1, 2))

	got, err := NewHostRepository(database).HostCoverageDetails(context.Background(), ids)
	require.NoError(t, err)
	assert.Equal(t, []HostCoverageDetail{
		{HostID: ids[0], OpenPorts: 5, IdentifiedPorts: 3, GuessedPorts: 1, Certificates: 2},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostCoverageDetails_Errors(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN`).WillReturnError(errors.New("boom"))
	_, err := NewHostRepository(database).HostCoverageDetails(context.Background(), []uuid.UUID{uuid.New()})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
