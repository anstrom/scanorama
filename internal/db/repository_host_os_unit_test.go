package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestBulkSetOS_SetsManualAndReclassifies(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`SET os_details = \(COALESCE\(CASE.*jsonb_build_object.*- 'manual_reason'.*`+
		`os_family = \$2, os_name = NULLIF\(\$3, ''\), os_version = NULLIF\(\$4, ''\), os_source = 'manual'`).
		WithArgs(pq.Array([]uuid.UUID{id}), "iOS", "Apple tvOS", "", "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectSignals(mock, id, "inferred")
	mock.ExpectExec(`device_type_source = 'inferred'`).WillReturnResult(sqlmock.NewResult(0, 1))

	n, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id},
		&ManualOS{Family: "iOS", Name: "Apple tvOS"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetOS_StoresTheReason(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`jsonb_build_object\('manual_reason', NULLIF\(\$5::text, ''\)\)`).
		WithArgs(pq.Array([]uuid.UUID{id}), "iOS", "Apple tvOS", "", "AirPlay receiver").
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectSignals(mock, id, "inferred")
	mock.ExpectExec(`device_type_source = 'inferred'`).WillReturnResult(sqlmock.NewResult(0, 1))

	_, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id},
		&ManualOS{Family: "iOS", Name: "Apple tvOS", Reason: "AirPlay receiver"})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetOS_AutomaticRestoresDetectedValues(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`os_details = CASE WHEN os_source IN \('manual', 'confirmed'\)\s+` +
		`THEN os_details - 'manual_reason'.*` +
		`os_family\s+= CASE WHEN os_source IN \('manual', 'confirmed'\)\s+THEN os_details->>'os_family'.*` +
		`os_source\s+= NULL`).
		WithArgs(pq.Array([]uuid.UUID{id})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectSignals(mock, id, "inferred")
	mock.ExpectExec(`device_type_source = 'inferred'`).WillReturnResult(sqlmock.NewResult(0, 1))

	n, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id}, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetOS_ReclassifyFailureIsNotAnError(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`os_source = 'manual'`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN host_snmp_data`).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id}, &ManualOS{Family: "Linux"})
	require.NoError(t, err, "the OS was saved")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetOS_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectExec(`UPDATE hosts`).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{uuid.New()}, nil)
	require.Error(t, err)
}

func TestSetManualOS_NotFound(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`os_source = 'manual'`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := NewHostRepository(db).SetManualOS(context.Background(), id, &ManualOS{Family: "Linux"})
	assert.True(t, errors.IsNotFound(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateOrUpdate_KeepsAUsersOS(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`os_family = CASE WHEN hosts.os_source IN \('manual', 'confirmed'\) THEN hosts.os_family\s+` +
		`ELSE COALESCE\(EXCLUDED.os_family, hosts.os_family\) END`).
		WillReturnRows(sqlmock.NewRows([]string{"first_seen", "last_seen"}))

	require.NoError(t, NewHostRepository(db).CreateOrUpdate(context.Background(), &Host{}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestConfirmOS_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectExec(`os_source = 'confirmed'`).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).ConfirmOS(context.Background(), uuid.New(), SeenOS{Family: "Linux"})
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}
