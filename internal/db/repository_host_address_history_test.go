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

func TestGetHostAddressDecisions(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	host := uuid.New()
	expect := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("SELECT .*FROM host_address_decisions.*FROM hosts h").WithArgs(host, 2, 4)
	}
	rows := func(data string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"total", "history"}).AddRow(4, data)
	}
	expect().WillReturnRows(rows("[]"))
	data, total, err := repo.GetHostAddressDecisions(t.Context(), host, 4, 2)
	require.NoError(t, err)
	assert.Equal(t, []HostAddressDecisionRecord{}, data)
	assert.Equal(t, int64(4), total)

	expect().WillReturnError(sql.ErrNoRows)
	_, _, err = repo.GetHostAddressDecisions(t.Context(), host, 4, 2)
	assert.True(t, apierrors.IsNotFound(err))
	expect().WillReturnError(sql.ErrConnDone)
	_, _, err = repo.GetHostAddressDecisions(t.Context(), host, 4, 2)
	require.ErrorIs(t, err, sql.ErrConnDone)
	expect().WillReturnRows(rows("bad JSON"))
	_, _, err = repo.GetHostAddressDecisions(t.Context(), host, 4, 2)
	require.ErrorContains(t, err, "decode host address decisions")
	require.NoError(t, mock.ExpectationsWereMet())
}
