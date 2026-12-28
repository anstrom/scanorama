package db

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

var productAnswerCols = []string{"id", "product", "model", "decisions", "status", "discovery", "ip", "mac"}

func TestHostProductsBatch(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewIdentityRepository(database)
	loadCatalog := func() (*identity.Catalog, error) { return nil, assert.AnError }
	page, err := repo.hostProducts(t.Context(), nil, loadCatalog)
	require.NoError(t, err)
	assert.Empty(t, page)

	ids := []uuid.UUID{uuid.New(), uuid.New()}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT h.id, h.product_confirmation_id").WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows(productAnswerCols).
			AddRow(ids[0], "devialet", nil, nil, ProductConfirmed, nil, "192.0.2.1", "").
			AddRow(ids[1], nil, nil, nil, ProductNone, nil, "192.0.2.2", ""))
	mock.ExpectQuery("FROM identity_observations").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg(), nil).
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectCommit()
	page, err = repo.hostProducts(t.Context(), ids, loadCatalog)
	require.NoError(t, err)
	assert.Equal(t, HostProducts{ConfirmedID: "devialet"}, page[ids[0]])
	assert.True(t, page[ids[1]].Declined)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHostProductsCatalogFailureRollsBack(t *testing.T) {
	database, mock := newMockDB(t)
	host := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT h.id, h.product_confirmation_id").
		WillReturnRows(sqlmock.NewRows(productAnswerCols))
	mock.ExpectQuery("FROM identity_observations").
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}).AddRow(host)).RowsWillBeClosed()
	mock.ExpectRollback()

	page, err := NewIdentityRepository(database).hostProducts(t.Context(), []uuid.UUID{host},
		func() (*identity.Catalog, error) { return nil, assert.AnError })
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, page)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHostProductsQueryFailure(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT h.id, h.product_confirmation_id").
		WillReturnRows(sqlmock.NewRows(productAnswerCols))
	mock.ExpectQuery("FROM identity_observations").WillReturnError(assert.AnError)
	mock.ExpectRollback()
	_, err := NewIdentityRepository(database).HostProducts(t.Context(), []uuid.UUID{uuid.New()})
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}
