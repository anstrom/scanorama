package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostRepository_ListHostsMissingVendor(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	id := uuid.New()

	mock.ExpectQuery("FROM hosts").WithArgs(uuid.Nil, 10).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address"}).AddRow(id.String(), "bc:24:11:00:00:01"))

	got, err := repo.ListHostsMissingVendor(context.Background(), uuid.Nil, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, id, got[0].ID)
	assert.Equal(t, "bc:24:11:00:00:01", got[0].MAC)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_ListHostsMissingVendor_EmptyIsNotNil(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	mock.ExpectQuery("FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address"}))

	got, err := repo.ListHostsMissingVendor(context.Background(), uuid.Nil, 10)
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_ListHostsMissingVendor_QueryError(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("FROM hosts").WillReturnError(errors.New("db down"))

	_, err := NewHostRepository(database).ListHostsMissingVendor(context.Background(), uuid.Nil, 10)
	assert.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

const vendorTestMAC = "bc:24:11:00:00:01"

func TestHostRepository_SetVendorIfEmpty_NoRowChanged(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec("UPDATE hosts SET vendor").
		WithArgs(id, "Acme", vendorTestMAC).WillReturnResult(sqlmock.NewResult(0, 0))

	repo := NewHostRepository(database)
	changed, err := repo.SetVendorIfEmpty(context.Background(), HostMAC{id, vendorTestMAC}, "Acme")
	require.NoError(t, err)
	assert.False(t, changed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_SetVendorIfEmpty_ExecError(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectExec("UPDATE hosts SET vendor").WillReturnError(errors.New("db down"))

	repo := NewHostRepository(database)
	_, err := repo.SetVendorIfEmpty(context.Background(), HostMAC{uuid.New(), vendorTestMAC}, "Acme")
	assert.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_SetVendorIfEmpty(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	id := uuid.New()
	mock.ExpectExec("UPDATE hosts SET vendor").
		WithArgs(id, "Acme", vendorTestMAC).WillReturnResult(sqlmock.NewResult(0, 1))

	changed, err := repo.SetVendorIfEmpty(context.Background(), HostMAC{id, vendorTestMAC}, "Acme")
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, mock.ExpectationsWereMet())
}
