package db

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

var productAnswerColumns = []string{
	"id", "product", "model", "decisions", "status", "pinned", "os_family", "os_name", "os_version",
}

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
		WillReturnRows(sqlmock.NewRows(productAnswerColumns).
			AddRow(ids[0], "devialet", nil, nil, ProductConfirmed, false, "", "", "").
			AddRow(ids[1], nil, nil, nil, ProductNone, false, "", "", ""))
	mock.ExpectQuery("FROM identity_observations").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg(), nil).
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery("SELECT host_id,host").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery("SELECT cert.host_id").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery("SELECT hosts.id, mdns.name").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "at"}).AddRow(ids[1], "player.local", time.Now()))
	mock.ExpectQuery("SELECT hosts.id, os.family").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "family"}).AddRow(ids[1], "Linux"))
	mock.ExpectCommit()
	page, err = repo.hostProducts(t.Context(), ids, loadCatalog)
	require.NoError(t, err)
	assert.Equal(t, HostProducts{ConfirmedID: "devialet"}, page[ids[0]])
	assert.True(t, page[ids[1]].Declined)
	assert.Equal(t, "player.local", page[ids[1]].MDNSName)
	assert.Equal(t, "Linux", page[ids[1]].OSFamily)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHostProductsCatalogFailureRollsBack(t *testing.T) {
	database, mock := newMockDB(t)
	host := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT h.id, h.product_confirmation_id").
		WillReturnRows(sqlmock.NewRows(productAnswerColumns))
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
		WillReturnRows(sqlmock.NewRows(productAnswerColumns))
	mock.ExpectQuery("FROM identity_observations").WillReturnError(assert.AnError)
	mock.ExpectRollback()
	_, err := NewIdentityRepository(database).HostProducts(t.Context(), []uuid.UUID{uuid.New()})
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReadOSFamilies_Errors(t *testing.T) {
	database, mock := newMockDB(t)
	columns := []string{"id", "family"}
	for name, rows := range map[string]*sqlmock.Rows{
		"query": nil,
		"scan":  sqlmock.NewRows(columns).AddRow("no host", "Linux"),
		"rows":  sqlmock.NewRows(columns).AddRow(uuid.New(), "Linux").RowError(0, assert.AnError),
	} {
		query := mock.ExpectQuery("SELECT hosts.id, os.family")
		if rows == nil {
			query.WillReturnError(assert.AnError)
		} else {
			query.WillReturnRows(rows)
		}
		out := map[uuid.UUID]HostProducts{}
		assert.Error(t, readOSFamilies(t.Context(), database, []uuid.UUID{uuid.New()}, evidenceWindow{}, out), name)
		assert.Empty(t, out, name)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReadMDNSNames_Errors(t *testing.T) {
	database, mock := newMockDB(t)
	columns := []string{"id", "name", "at"}
	for name, rows := range map[string]*sqlmock.Rows{
		"query": nil,
		"scan":  sqlmock.NewRows(columns).AddRow("no host", "player.local", time.Now()),
		"rows":  sqlmock.NewRows(columns).AddRow(uuid.New(), "player.local", time.Now()).RowError(0, assert.AnError),
	} {
		query := mock.ExpectQuery("SELECT hosts.id, mdns.name")
		if rows == nil {
			query.WillReturnError(assert.AnError)
		} else {
			query.WillReturnRows(rows)
		}
		err := readMDNSNames(t.Context(), database, []uuid.UUID{uuid.New()}, evidenceWindow{},
			func(uuid.UUID, string, time.Time) { t.Error("no name was read", name) })
		assert.Error(t, err, name)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}
