package db

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

// expectOSDecisions expects that a change of the OS of a host locks the host and reads
// its live decisions, which are none.
func expectOSDecisions(mock sqlmock.Sqlmock, id uuid.UUID) {
	mock.ExpectQuery(`FROM hosts WHERE id = \$1 FOR NO KEY UPDATE`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"address"}).AddRow("192.0.2.1"))
	mock.ExpectQuery(`FROM identity_decisions`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
}

// expectOSPin expects that a decision is stored that pins an OS.
func expectOSPin(mock sqlmock.Sqlmock, id uuid.UUID, target identity.Target, family, reason string) {
	expectOSDecisions(mock, id)
	mock.ExpectExec(`INSERT INTO identity_decisions`).WithArgs(sqlmock.AnyArg(), id, "select", "os", "", "", 0, "",
		target.ProductID, target.Label, family, "", "", "", false, reason, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	for _, statement := range []string{
		`INSERT INTO identity_decision_supersedes`, `DELETE FROM identity_live_decisions`,
		`INSERT INTO identity_live_decisions`,
	} {
		mock.ExpectExec(statement).WillReturnResult(sqlmock.NewResult(0, 1))
	}
}

func expectLockedHosts(mock sqlmock.Sqlmock, ids ...uuid.UUID) {
	rows := sqlmock.NewRows([]string{"id"})
	for _, id := range ids {
		rows.AddRow(id)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM hosts .* ORDER BY id FOR NO KEY UPDATE`).WillReturnRows(rows)
}

func TestBulkSetOS_SetsManualAndReclassifies(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLockedHosts(mock, id)
	mock.ExpectExec(`SET os_details = \(COALESCE\(CASE.*jsonb_build_object.*- 'manual_reason'.*`+
		`jsonb_build_object\('manual_reason', NULLIF\(\$5::text, ''\)\).*`+
		`os_family = NULLIF\(\$2, ''\), os_name = NULLIF\(\$3, ''\), `+
		`os_version = NULLIF\(\$4, ''\), os_source = 'manual'`).
		WithArgs(pq.Array([]uuid.UUID{id}), "iOS", "tvOS", "", "AirPlay receiver").
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectOSPin(mock, id, identity.Target{ProductID: "apple-tvos"}, "iOS", "AirPlay receiver")
	mock.ExpectCommit()
	expectRefreshed(mock, id, "inferred")

	n, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id},
		&ManualOS{Family: "iOS", Name: "tvOS", Reason: "AirPlay receiver"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func expectOSEvidence(mock sqlmock.Sqlmock) {
	expectSignalsOf(mock, nil)
	mock.ExpectQuery("JOIN dns_cache").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("FROM certificates").WillReturnRows(sqlmock.NewRows([]string{"id"}))
}

func expectOSReports(mock sqlmock.Sqlmock) {
	defer expectOSEvidence(mock)
	expectOSInputs(mock)
}

func expectOSInputs(mock sqlmock.Sqlmock) {
	queries := []string{`LEFT JOIN address_periods`, `FROM identity_decisions`, `FROM identity_observations`}
	for _, query := range queries {
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	}
}

func TestBulkSetOS_AutomaticRestoresDetectedValues(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLockedHosts(mock, id)
	expectOSReports(mock)
	mock.ExpectExec(`os_source = NULL, os_details = h.os_details - 'manual_reason'.*FROM jsonb_to_recordset`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectOSDecisions(mock, id) // no pin to end
	mock.ExpectCommit()
	expectRefreshed(mock, id, "inferred")

	n, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id}, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetOS_ReclassifyFailureIsNotAnError(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLockedHosts(mock, id)
	mock.ExpectExec(`os_source = 'manual'`).WillReturnResult(sqlmock.NewResult(0, 1))
	expectOSPin(mock, id, identity.Target{}, "Linux", "")
	mock.ExpectCommit()
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id}, &ManualOS{Family: "Linux"})
	require.NoError(t, err, "the OS was saved")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A failure at any step changes no host.
func TestBulkSetOS_DBError(t *testing.T) {
	for _, fails := range []string{"begin", "lock", "update", "decision", "commit"} {
		t.Run(fails, func(t *testing.T) {
			db, mock := newMockDB(t)
			id := uuid.New()
			switch fails {
			case "begin":
				mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
			case "lock":
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT id FROM hosts`).WillReturnError(sql.ErrConnDone)
			case "update":
				expectLockedHosts(mock, id)
				expectOSReports(mock)
				mock.ExpectExec(`UPDATE hosts`).WillReturnError(sql.ErrConnDone)
			default:
				expectLockedHosts(mock, id)
				expectOSReports(mock)
				mock.ExpectExec(`UPDATE hosts`).WillReturnResult(sqlmock.NewResult(0, 1))
				if fails == "decision" {
					mock.ExpectQuery(`FROM hosts WHERE id = \$1 FOR NO KEY UPDATE`).WillReturnError(sql.ErrConnDone)
				} else {
					expectOSDecisions(mock, id)
					mock.ExpectCommit().WillReturnError(sql.ErrConnDone)
				}
			}
			if fails != "begin" && fails != "commit" {
				mock.ExpectRollback()
			}
			n, err := NewHostRepository(db).BulkSetOS(context.Background(), []uuid.UUID{id}, nil)
			require.Error(t, err)
			assert.Zero(t, n)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// What can't be a decision is refused before anything is written.
func TestManualOS_Invalid(t *testing.T) {
	db, mock := newMockDB(t)
	repo, long := NewHostRepository(db), strings.Repeat("x", 121)
	for name, os := range map[string]ManualOS{
		"unknown family": {Family: "Plan 9"},
		"no family":      {Name: "Debian"},
		"long name":      {Family: "Linux", Name: long},
	} {
		_, err := repo.BulkSetOS(t.Context(), []uuid.UUID{uuid.New()}, &os)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "set %s: %v", name, err)
		_, err = repo.ConfirmOS(t.Context(), uuid.New(), SeenOS{Family: os.Family, Name: os.Name})
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "confirm %s: %v", name, err)
		_, err = repo.CreateHost(t.Context(),
			CreateHostInput{IPAddress: "192.0.2.1", OSFamily: os.Family, OSName: os.Name})
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "create %s: %v", name, err)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualOS_NotFound(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLockedHosts(mock)
	mock.ExpectExec(`os_source = 'manual'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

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
	const read, write, pin = `FROM identity_observations`, `os_source = 'confirmed'`, "pin"
	steps := []string{lock, host, decisions, read, write}
	for _, fails := range append(steps, pin, "commit") {
		t.Run(fails, func(t *testing.T) {
			db, mock := newMockDB(t)
			id := uuid.New()
			mock.ExpectBegin()
			rows := map[string]*sqlmock.Rows{
				lock: sqlmock.NewRows([]string{"manual"}).AddRow(false),
				host: sqlmock.NewRows([]string{"id", "address", "period", "floating", "vacated", "form", "mac",
					"hostname", "shared_mac"}).
					AddRow(id, "192.0.2.1", 1, false, false, "", "", "", false),
				decisions: sqlmock.NewRows([]string{"host_id"}),
				read: sqlmock.NewRows([]string{"host_id", "id", "address", "port", "transport", "virtual_host", "state",
					"source", "observed_at", "evidence"}).
					AddRow(id, "o1", "192.0.2.1", 0, "", "", "", "host-os", time.Now().Add(-time.Hour),
						`[{"signal":"os","family":"Linux","accuracy":100,"open_and_closed_tcp":true}]`),
			}
			for _, step := range steps {
				if step == write {
					expectOSEvidence(mock)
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
			switch fails {
			case pin:
				mock.ExpectQuery(`FROM hosts WHERE id = \$1 FOR NO KEY UPDATE`).WillReturnError(sql.ErrConnDone)
			case "commit":
				expectOSDecisions(mock, id)
				for range 4 {
					mock.ExpectExec(`identity_`).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				mock.ExpectCommit().WillReturnError(sql.ErrConnDone)
			}
			if fails != "commit" {
				mock.ExpectRollback()
			}
			_, err := NewHostRepository(db).ConfirmOS(context.Background(), id, SeenOS{Family: "Linux"})
			require.Error(t, err)
			assert.False(t, errors.IsConflict(err), "%v", err)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
