package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestGetHostIdentityMatches(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	ctx, host := context.Background(), uuid.New()
	query := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("WITH observed_names.*FROM selected").WithArgs(host, 5, 10, nil)
	}
	rows := func(data string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"total", "matches"}).AddRow(7, data)
	}
	query().WillReturnRows(rows("[]"))
	data, total, err := repo.GetHostIdentityMatches(ctx, host, 10, 5)
	require.NoError(t, err)
	assert.Equal(t, []HostIdentityMatch{}, data)
	assert.Equal(t, int64(7), total)

	query().WillReturnError(sql.ErrNoRows)
	_, _, err = repo.GetHostIdentityMatches(ctx, host, 10, 5)
	assert.True(t, apierrors.IsNotFound(err))
	query().WillReturnError(sql.ErrConnDone)
	_, _, err = repo.GetHostIdentityMatches(ctx, host, 10, 5)
	require.Error(t, err)
	assert.False(t, apierrors.IsNotFound(err))
	query().WillReturnRows(rows("invalid"))
	_, _, err = repo.GetHostIdentityMatches(ctx, host, 10, 5)
	require.ErrorContains(t, err, "decode host identity matches")
	require.NoError(t, mock.ExpectationsWereMet())
}
