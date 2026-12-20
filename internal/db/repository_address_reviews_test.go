package db

import (
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestListAddressReviewsErrors(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDeviceRepository(database)
	mock.ExpectQuery("WITH affected").WithArgs(5, 10).WillReturnError(sqlmock.ErrCancelled)
	mock.ExpectQuery("WITH affected").WithArgs(5, 10).
		WillReturnRows(sqlmock.NewRows([]string{"total", "reviews"}).AddRow(11, "invalid JSON"))
	for range 2 {
		rows, total, err := repo.ListAddressReviews(t.Context(), 10, 5)
		require.Error(t, err)
		require.Nil(t, rows)
		require.Zero(t, total)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
