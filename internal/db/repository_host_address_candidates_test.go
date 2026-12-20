package db

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestHostAddressCandidatePage(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	host := uuid.New()
	query := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("WITH reports AS .*FROM host_address_candidates").WithArgs(host, 5, 10, nil)
	}
	rows := func(data string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"total", "data"}).AddRow(7, data)
	}
	query().WillReturnRows(rows("[]"))
	data, total, err := repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.NoError(t, err)
	assert.Equal(t, []HostAddressCandidate{}, data)
	assert.Equal(t, int64(7), total)

	query().WillReturnError(sql.ErrNoRows)
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	assert.True(t, apierrors.IsNotFound(err))
	query().WillReturnError(sql.ErrConnDone)
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.ErrorIs(t, err, sql.ErrConnDone)
	query().WillReturnRows(rows("bad JSON"))
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.ErrorContains(t, err, "decode host address candidates")
	require.NoError(t, mock.ExpectationsWereMet())
}
