package db

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostPlatformBatch(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewIdentityRepository(database)
	page, err := repo.HostPlatform(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, page)

	ids := []uuid.UUID{uuid.New(), uuid.New()}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT host_id,host").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery("SELECT cert.host_id").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery("SELECT hosts.id, mdns.name").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "at"}).AddRow(ids[1], "player.local", time.Now()))
	mock.ExpectQuery("SELECT hosts.id, os.family").WithArgs(pq.Array(ids), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "family"}).AddRow(ids[1], "Linux"))
	mock.ExpectCommit()
	page, err = repo.HostPlatform(t.Context(), ids)
	require.NoError(t, err)
	assert.NotContains(t, page, ids[0])
	assert.Equal(t, "player.local", page[ids[1]].MDNSName)
	assert.Equal(t, "Linux", page[ids[1]].OSFamily)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHostPlatformQueryFailure(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("FROM identity_observations").WillReturnError(assert.AnError)
	mock.ExpectRollback()
	_, err := NewIdentityRepository(database).HostPlatform(t.Context(), []uuid.UUID{uuid.New()})
	assert.Error(t, err)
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
		out := map[uuid.UUID]HostPlatform{}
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
