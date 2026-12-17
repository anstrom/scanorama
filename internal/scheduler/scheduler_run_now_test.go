package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

func TestRunNow_UnknownJob(t *testing.T) {
	s, _ := schedulerWithJob(t, true)

	assert.ErrorIs(t, s.RunNow(uuid.New()), ErrJobNotScheduled)
}

func TestRunNow_DroppedJob(t *testing.T) {
	s, jobID := schedulerWithJob(t, true)
	s.jobs[jobID].dropped = true

	assert.ErrorIs(t, s.RunNow(jobID), ErrJobNotScheduled, "a disabled or deleted job never starts again")
}

func TestRunNow_AlreadyRunning(t *testing.T) {
	s, jobID := schedulerWithJob(t, true)
	s.jobs[jobID].Running = true

	assert.ErrorIs(t, s.RunNow(jobID), ErrJobRunning)
}

func TestRunNow_InvalidConfig(t *testing.T) {
	s, jobID := schedulerWithJob(t, true)
	s.jobs[jobID].Config.Config = db.JSONB("not json")

	assert.Error(t, s.RunNow(jobID))
}

// RunNow runs the job's own runner, the one its cron entry calls: a scan job
// resolves its stored network, and the run records its last_run.
func TestRunNow_RunsTheScheduledJobOnce(t *testing.T) {
	database, mock := newMockDB(t)
	networkID := uuid.New().String()
	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", false))
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.jobs[jobID].Config.Config = db.JSONB(`{"network_id":"` + networkID + `"}`)

	require.NoError(t, s.RunNow(jobID))

	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil },
		2*time.Second, 10*time.Millisecond, "the scan job runs with its stored config")
}

// A smart scan run claims its job like the other types and records its run,
// so a run started with RunNow shows up as the schedule's last run.
func TestExecuteSmartScanJob_RecordsTheRun(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	queued := 0
	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.smartScan = &mockSmartScanBatcher{
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) {
			queued++
			return &services.BatchResult{}, nil
		},
	}

	s.executeSmartScanJob(jobID, SmartScanJobConfig{})

	assert.Equal(t, 1, queued)
	assert.False(t, s.jobs[jobID].Running, "released after the run")
	assert.NoError(t, mock.ExpectationsWereMet(), "last_run is recorded")
}

func TestExecuteSmartScanJob_SkipsWhileRunning(t *testing.T) {
	queued := 0
	s, jobID := schedulerWithJob(t, true)
	s.smartScan = &mockSmartScanBatcher{
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) {
			queued++
			return &services.BatchResult{}, nil
		},
	}
	s.jobs[jobID].Running = true

	s.executeSmartScanJob(jobID, SmartScanJobConfig{})

	assert.Zero(t, queued, "a run already in progress keeps the job")
	assert.ErrorIs(t, s.RunNow(jobID), ErrJobRunning)
}

// A smart scan schedule without a score threshold uses the documented
// default, as its detail panel shows, rather than no score filter at all.
func TestExecuteSmartScanJob_DefaultScoreThreshold(t *testing.T) {
	var got services.BatchFilter
	s, jobID := schedulerWithJob(t, true)
	s.smartScan = &mockSmartScanBatcher{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			got = f
			return &services.BatchResult{}, nil
		},
	}

	s.executeSmartScanJob(jobID, SmartScanJobConfig{})

	assert.Equal(t, defaultSmartScanScoreThreshold, got.ScoreThreshold)
}
