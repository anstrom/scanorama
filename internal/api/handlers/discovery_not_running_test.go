package handlers

import (
	"context"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/scanning"
)

// A queued job that was stopped before a worker took it, with nothing left to
// cancel it, keeps the status the stop set.
func TestDiscoveryJobExecute_JobNoLongerRunning(t *testing.T) {
	raw, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	// The engine finds no running job to stamp.
	mock.ExpectExec(`UPDATE discovery_jobs SET started_at`).WillReturnResult(sqlmock.NewResult(0, 0))

	// No expectations: the store must not be written to.
	store := mocks.NewMockDiscoveryStore(gomock.NewController(t))
	job := &discoveryJob{
		jobID:     uuid.New(),
		network:   "192.0.2.0/29",
		method:    db.DiscoveryMethodPing,
		engine:    discovery.NewEngine(&db.DB{DB: sqlx.NewDb(raw, "sqlmock")}),
		database:  store,
		logger:    createTestLogger(),
		cancelCtx: context.Background(),
		cleanup:   func() {},
	}

	assert.ErrorIs(t, job.Execute(context.Background()), scanning.ErrScanStopped)
	assert.NoError(t, mock.ExpectationsWereMet())
}
