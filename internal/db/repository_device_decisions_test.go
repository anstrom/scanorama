package db

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	lockSuggestion = "SELECT h.id, s.device_id, h.device_id"
	saveSuggestion = "INSERT INTO device_suggestion_decisions"
	readDecision   = "SELECT d.action FROM device_suggestion_decisions"
)

func TestSuggestionDecisionWrite(t *testing.T) {
	for _, action := range []string{decisionMerge, decisionSeparate} {
		t.Run(action, func(t *testing.T) {
			database, mock := newMockDB(t)
			id, host, device := uuid.New(), uuid.New(), uuid.New()
			actor := DecisionActor{Kind: "oidc", Name: "Pat", OIDCIssuer: "issuer", OIDCSubject: "subject"}
			mock.ExpectBegin()
			mock.ExpectQuery(lockSuggestion).WithArgs(id).
				WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "current"}).AddRow(host, device, nil))
			if action == decisionMerge {
				mock.ExpectQuery("WITH RECURSIVE inherited").WithArgs(host, device).
					WillReturnRows(sqlmock.NewRows([]string{"blocked"}).AddRow(false))
			}
			mock.ExpectQuery(saveSuggestion).WithArgs(id, action, "oidc", "Pat", "", "issuer", "subject").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
			if action == decisionMerge {
				mock.ExpectExec("UPDATE hosts SET device_id").WithArgs(device, host).
					WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("DELETE FROM device_suggestions").WithArgs(id).
					WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				mock.ExpectExec("UPDATE device_suggestions SET dismissed").WithArgs(id).
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectCommit()
			repo := NewDeviceRepository(database)
			decide := repo.AcceptSuggestion
			if action == decisionSeparate {
				decide = repo.DismissSuggestion
			}
			require.NoError(t, decide(context.Background(), id, actor))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSuggestionDecisionReplay(t *testing.T) {
	for _, tc := range []struct {
		name, previous string
		err            error
		code           errors.ErrorCode
	}{
		{"same choice", decisionMerge, nil, ""},
		{"another choice", decisionSeparate, nil, errors.CodeConflict},
		{"missing or stale", "", sql.ErrNoRows, errors.CodeNotFound},
		{"lookup failed", "", sql.ErrConnDone, errors.CodeDatabaseQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			id := uuid.New()
			mock.ExpectBegin()
			mock.ExpectQuery(lockSuggestion).WithArgs(id).WillReturnError(sql.ErrNoRows)
			lookup := mock.ExpectQuery(readDecision).WithArgs(id)
			if tc.err != nil {
				lookup.WillReturnError(tc.err)
			} else {
				lookup.WillReturnRows(sqlmock.NewRows([]string{"action"}).AddRow(tc.previous))
			}
			mock.ExpectRollback()
			repo := NewDeviceRepository(database)
			err := repo.AcceptSuggestion(context.Background(), id, DecisionActor{Kind: "config_key"})
			if tc.code == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.True(t, errors.IsCode(err, tc.code), "%v", err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSuggestionDecisionRollback(t *testing.T) {
	for _, stage := range []string{"begin", "lock", "record", "attach", "delete", "dismiss", "commit"} {
		t.Run(stage, func(t *testing.T) {
			database, mock := newMockDB(t)
			id, host, device := uuid.New(), uuid.New(), uuid.New()
			setup := func() {
				b := mock.ExpectBegin()
				if stage == "begin" {
					b.WillReturnError(sql.ErrConnDone)
					return
				}
				lock := mock.ExpectQuery(lockSuggestion).WithArgs(id)
				if stage == "lock" {
					lock.WillReturnError(sql.ErrConnDone)
					return
				}
				lock.WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "current"}).AddRow(host, device, nil))
				if stage != "dismiss" {
					mock.ExpectQuery("WITH RECURSIVE inherited").WithArgs(host, device).
						WillReturnRows(sqlmock.NewRows([]string{"blocked"}).AddRow(false))
				}
				write := mock.ExpectQuery(saveSuggestion).WithArgs(id, sqlmock.AnyArg(), "config_key", "", "", "", "")
				if stage == "record" {
					write.WillReturnError(sql.ErrConnDone)
					return
				}
				write.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
				if stage == "dismiss" {
					mock.ExpectExec("UPDATE device_suggestions").WithArgs(id).WillReturnError(sql.ErrConnDone)
					return
				}
				attach := mock.ExpectExec("UPDATE hosts SET device_id").WithArgs(device, host)
				if stage == "attach" {
					attach.WillReturnError(sql.ErrConnDone)
					return
				}
				attach.WillReturnResult(sqlmock.NewResult(0, 1))
				remove := mock.ExpectExec("DELETE FROM device_suggestions").WithArgs(id)
				if stage == "delete" {
					remove.WillReturnError(sql.ErrConnDone)
					return
				}
				remove.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit().WillReturnError(sql.ErrConnDone)
			}
			setup()
			if stage != "begin" && stage != "commit" {
				mock.ExpectRollback()
			}
			repo := NewDeviceRepository(database)
			decide := repo.AcceptSuggestion
			if stage == "dismiss" {
				decide = repo.DismissSuggestion
			}
			err := decide(context.Background(), id, DecisionActor{Kind: "config_key"})
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeDatabaseQuery), "%v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestGetDeviceDecisions(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDeviceRepository(database)
	ctx := context.Background()
	host := uuid.New()
	query := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("SELECT count.*FROM device_suggestion_decisions").WithArgs(host, 10, 20)
	}
	query().WillReturnRows(sqlmock.NewRows([]string{"count", "page"}).AddRow(3, "[]"))
	data, total, err := repo.GetDeviceDecisions(ctx, host, 20, 10)
	require.NoError(t, err)
	assert.Equal(t, []DeviceDecision{}, data)
	assert.Equal(t, int64(3), total)
	query().WillReturnError(sql.ErrNoRows)
	_, _, err = repo.GetDeviceDecisions(ctx, host, 20, 10)
	assert.True(t, errors.IsNotFound(err))
	query().WillReturnError(fmt.Errorf("connection reset"))
	_, _, err = repo.GetDeviceDecisions(ctx, host, 20, 10)
	require.Error(t, err)
	assert.False(t, errors.IsNotFound(err))
	query().WillReturnRows(sqlmock.NewRows([]string{"count", "page"}).AddRow(1, "bad"))
	_, _, err = repo.GetDeviceDecisions(ctx, host, 20, 10)
	require.ErrorContains(t, err, "decode device decisions")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSuggestionInheritedGuard(t *testing.T) {
	for _, fail := range []bool{false, true} {
		database, mock := newMockDB(t)
		id, host, device := uuid.New(), uuid.New(), uuid.New()
		mock.ExpectBegin()
		mock.ExpectQuery(lockSuggestion).WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "current"}).AddRow(host, device, nil))
		check := mock.ExpectQuery("WITH RECURSIVE inherited").WithArgs(host, device)
		code := errors.CodeConflict
		if fail {
			check.WillReturnError(sql.ErrConnDone)
			code = errors.CodeDatabaseQuery
		} else {
			check.WillReturnRows(sqlmock.NewRows([]string{"blocked"}).AddRow(true))
		}
		mock.ExpectRollback()
		err := NewDeviceRepository(database).AcceptSuggestion(t.Context(), id, DecisionActor{Kind: "config_key"})
		require.True(t, errors.IsCode(err, code), "%v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
