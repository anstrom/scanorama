package db

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefreshQueryFailures(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewRefreshRepository(database)
	ctx := t.Context()
	id := uuid.New()
	ids := []uuid.UUID{id}
	mock.ExpectQuery("SELECT status FROM discovery_jobs").WillReturnError(sql.ErrConnDone)
	_, err := repo.Discovery(ctx, id, time.Now())
	require.Error(t, err)
	mock.ExpectQuery("SELECT h.id FROM hosts").WillReturnError(sql.ErrConnDone)
	_, err = repo.Hosts(ctx, ids)
	require.Error(t, err)
	mock.ExpectQuery("SELECT sj.id FROM scan_jobs").WillReturnError(sql.ErrConnDone)
	_, err = repo.Jobs(ctx, ids)
	require.Error(t, err)
	mock.ExpectQuery("SELECT EXISTS").WillReturnError(sql.ErrConnDone)
	_, err = repo.StageCovered(ctx, StageKey{}, time.Now())
	require.Error(t, err)
	mock.ExpectQuery("SELECT id,status FROM scan_jobs").WillReturnError(sql.ErrConnDone)
	_, err = repo.ScanStates(ctx, ids)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
