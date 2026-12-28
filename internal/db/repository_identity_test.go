package db

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/lifecycle"
)

var hostLockColumns = []string{"address", "ip_vacated", "pinned", "os_family", "os_name", "os_version"}

func TestIdentityScheduleStorage(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewIdentityRepository(database)
	bundled := lifecycle.Bundled()
	const read = "SELECT snapshot FROM identity_schedules WHERE fetched_at >="
	mock.ExpectQuery(read).WithArgs(bundled.FetchedAt).
		WillReturnRows(sqlmock.NewRows([]string{"snapshot"}))
	s, err := repo.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, bundled, s)

	mock.ExpectQuery(read).WithArgs(bundled.FetchedAt).
		WillReturnRows(sqlmock.NewRows([]string{"snapshot"}).AddRow([]byte(`{}`)))
	_, err = repo.Snapshot(t.Context())
	assert.Error(t, err, "corrupt stored schedules must not be treated as current")

	assert.ErrorIs(t, repo.SaveSnapshot(t.Context(), lifecycle.Snapshot{}), ErrInvalidIdentity)
	writeErr := errors.New("storage unavailable")
	mock.ExpectExec("INSERT INTO identity_schedules").
		WithArgs(s.ID, s.FetchedAt, sqlmock.AnyArg()).WillReturnError(writeErr)
	assert.ErrorIs(t, repo.SaveSnapshot(t.Context(), s), writeErr)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestIdentityReevaluationContinuesAfterHostFailure(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewIdentityRepository(database)
	first, removed := uuid.New(), uuid.New()
	mock.ExpectQuery("SELECT DISTINCT host_id FROM identity_observations").
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}).AddRow(first).AddRow(removed))
	const lock = "SELECT host\\(ip_address\\), ip_vacated, .* FROM hosts WHERE id=.* FOR NO KEY UPDATE"
	lockErr := errors.New("lock timeout")
	mock.ExpectBegin()
	mock.ExpectQuery(lock).WithArgs(first).WillReturnError(lockErr)
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectQuery(lock).WithArgs(removed).WillReturnRows(sqlmock.NewRows(hostLockColumns))
	mock.ExpectRollback()
	assert.ErrorIs(t, repo.Reevaluate(t.Context(), false), lockErr)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestIdentityReevaluationEmptyInventory(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT DISTINCT host_id FROM identity_observations").
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	require.NoError(t, NewIdentityRepository(database).Reevaluate(t.Context(), false))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestIdentityReevaluationLoadsScheduleAfterHostLock(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectQuery("SELECT DISTINCT host_id FROM identity_observations").
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}).AddRow(id))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT host.*FOR NO KEY UPDATE").WithArgs(id).
		WillReturnRows(sqlmock.NewRows(hostLockColumns).AddRow("192.0.2.1", false, false, "", "", ""))
	readErr := errors.New("schedule read failed")
	mock.ExpectQuery("SELECT snapshot FROM identity_schedules").WillReturnError(readErr)
	mock.ExpectRollback()
	assert.ErrorIs(t, NewIdentityRepository(database).Reevaluate(t.Context(), false), readErr)
	assert.NoError(t, mock.ExpectationsWereMet())
}
