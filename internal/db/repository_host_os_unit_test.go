package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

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
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM hosts\s+LEFT JOIN host_snmp_data`).WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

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
		`ELSE NULLIF\(COALESCE\(\?, hosts.os_family\), ''\) END`).
		WillReturnRows(sqlmock.NewRows([]string{"first_seen", "last_seen"}))

	require.NoError(t, NewHostRepository(db).CreateOrUpdate(context.Background(), &Host{}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A failure at any step stores neither the observation nor the OS columns.
func TestUpdateDetectedOS_Errors(t *testing.T) {
	const store, update = `INSERT INTO identity_observations`, `UPDATE hosts SET os_family`
	const count, commit = "count", "commit"
	for _, fails := range []string{"begin", store, update, count, commit} {
		t.Run(fails, func(t *testing.T) {
			db, mock := newMockDB(t)
			now := time.Now()
			begin := mock.ExpectBegin()
			if fails == "begin" {
				begin.WillReturnError(sql.ErrConnDone)
			} else {
				stored := mock.ExpectQuery(`FROM evidence_owner.*` + store)
				stored.WillReturnRows(sqlmock.NewRows([]string{"id", "observed_at"}).AddRow(uuid.NewString(), now))
				if fails == store {
					stored.WillReturnError(sql.ErrConnDone)
				} else {
					updated := mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 1))
					switch fails {
					case update:
						updated.WillReturnError(sql.ErrConnDone)
					case count:
						updated.WillReturnResult(sqlmock.NewErrorResult(sql.ErrConnDone))
					case commit:
						mock.ExpectCommit().WillReturnError(sql.ErrConnDone)
					}
				}
				if fails != commit {
					mock.ExpectRollback()
				}
			}
			stored, err := NewHostRepository(db).UpdateDetectedOS(context.Background(), "192.0.2.1", EvidenceRead{},
				&Host{ID: uuid.New(), OSDetectedAt: &now})
			require.Error(t, err)
			assert.False(t, stored)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUpdateDetectedOS_NeedsDetectionTime(t *testing.T) {
	db, mock := newMockDB(t)

	stored, err := NewHostRepository(db).UpdateDetectedOS(context.Background(), "192.0.2.1", EvidenceRead{},
		&Host{ID: uuid.New()})
	require.ErrorContains(t, err, "no detection time")
	assert.False(t, stored)
	assert.NoError(t, mock.ExpectationsWereMet(), "nothing is written")
}

// A failure at any step leaves the OS as it was.
func TestConfirmOS_DBError(t *testing.T) {
	const lock, host, decisions = `FOR NO KEY UPDATE`, `LEFT JOIN address_periods`, `FROM identity_decisions`
	const read, write = `FROM identity_observations`, `os_source = 'confirmed'`
	steps := []string{lock, host, decisions, read, write}
	for _, fails := range append(steps, "commit") {
		t.Run(fails, func(t *testing.T) {
			db, mock := newMockDB(t)
			id := uuid.New()
			mock.ExpectBegin()
			rows := map[string]*sqlmock.Rows{
				lock: sqlmock.NewRows([]string{"manual"}).AddRow(false),
				host: sqlmock.NewRows([]string{"id", "address", "period", "floating", "vacated", "form", "mac",
					"hostname", "shared_mac", "seen"}).
					AddRow(id, "192.0.2.1", 1, false, false, "", "", "", false, nil),
				decisions: sqlmock.NewRows([]string{"host_id"}),
				read: sqlmock.NewRows([]string{"host_id", "id", "address", "port", "transport", "virtual_host", "state",
					"source", "observed_at", "evidence"}).
					AddRow(id, "o1", "192.0.2.1", 0, "", "", "", "host-os", time.Now().Add(-time.Hour),
						`[{"signal": "os", "family": "Linux", "name": "", "version": ""}]`),
			}
			for _, step := range steps {
				if step == write {
					stored := mock.ExpectExec(step).WillReturnResult(sqlmock.NewResult(0, 1))
					if fails == step {
						stored.WillReturnError(sql.ErrConnDone)
					}
					break
				}
				query := mock.ExpectQuery(step).WillReturnRows(rows[step])
				if fails == step {
					query.WillReturnError(sql.ErrConnDone)
					break
				}
			}
			if fails == "commit" {
				mock.ExpectCommit().WillReturnError(sql.ErrConnDone)
			} else {
				mock.ExpectRollback()
			}
			_, err := NewHostRepository(db).ConfirmOS(context.Background(), id, SeenOS{Family: "Linux"})
			require.Error(t, err)
			assert.False(t, errors.IsConflict(err), "%v", err)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
