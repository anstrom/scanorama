package db

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProductCountsReadFailure(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnError(errors.New("read failed"))
	mock.ExpectRollback()
	_, err := repo.ProductCounts(t.Context())
	require.Error(t, err)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	counts, err := repo.ProductCounts(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]int{}, counts)
	require.NoError(t, mock.ExpectationsWereMet())
}
