package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const hourlyCron = "0 * * * *"

var scheduledJobCols = []string{
	"id", "name", "type", "cron_expression",
	"config", "enabled", "last_run", "next_run", "created_at",
}

// runningScheduler returns a started scheduler backed by sqlmock, with the
// given jobs already registered as Start would have loaded them.
func runningScheduler(t *testing.T, jobs ...*db.ScheduledJob) (*Scheduler, sqlmock.Sqlmock) {
	t.Helper()
	database, mock := newMockDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	s := &Scheduler{
		db:      database,
		jobs:    make(map[uuid.UUID]*ScheduledJob),
		mu:      sync.RWMutex{},
		ctx:     ctx,
		cancel:  cancel,
		cron:    newCron(),
		running: true,
	}
	for _, job := range jobs {
		require.NoError(t, s.processScheduledJob(job))
	}
	return s, mock
}

func discoveryJob(name, network string) *db.ScheduledJob {
	cfg, _ := json.Marshal(DiscoveryJobConfig{Network: network, Method: "ping"})
	return &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           name,
		Type:           db.ScheduledJobTypeDiscovery,
		CronExpression: hourlyCron,
		Config:         db.JSONB(cfg),
		Enabled:        true,
		CreatedAt:      time.Now(),
	}
}

func jobRows(jobs ...*db.ScheduledJob) *sqlmock.Rows {
	rows := sqlmock.NewRows(scheduledJobCols)
	for _, j := range jobs {
		rows.AddRow(j.ID, j.Name, j.Type, j.CronExpression, []byte(j.Config), j.Enabled, nil, nil, j.CreatedAt)
	}
	return rows
}

func TestReload_BeforeStart_DoesNothing(t *testing.T) {
	s, mock := runningScheduler(t)
	s.running = false

	// No query is expected: sqlmock fails the call if one is made.
	require.NoError(t, s.Reload(context.Background()))
	assert.Empty(t, s.jobs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_RegistersJobCreatedAfterStart(t *testing.T) {
	s, mock := runningScheduler(t)
	created := discoveryJob("nightly", "10.0.0.0/24")
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(created))

	require.NoError(t, s.Reload(context.Background()))

	require.Contains(t, s.jobs, created.ID)
	entries := s.cron.Entries()
	require.Len(t, entries, 1)
	assert.Equal(t, s.jobs[created.ID].CronID, entries[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_DropsJobThatIsNoLongerEnabled(t *testing.T) {
	kept := discoveryJob("kept", "10.0.0.0/24")
	gone := discoveryJob("gone", "10.0.1.0/24")
	s, mock := runningScheduler(t, kept, gone)
	keptCronID := s.jobs[kept.ID].CronID

	// A disabled or deleted schedule is absent from the enabled-jobs query.
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(kept))

	require.NoError(t, s.Reload(context.Background()))

	assert.NotContains(t, s.jobs, gone.ID)
	require.Contains(t, s.jobs, kept.ID)
	entries := s.cron.Entries()
	require.Len(t, entries, 1)
	assert.Equal(t, keptCronID, entries[0].ID, "an unchanged job keeps its cron entry")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_ReplacesChangedJobAndKeepsItsRunState(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	oldCronID := s.jobs[job.ID].CronID
	lastRun := time.Now().Add(-time.Minute)
	s.jobs[job.ID].Running = true
	s.jobs[job.ID].LastRun = lastRun

	changed := *job
	changed.CronExpression = "*/5 * * * *"
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(&changed))

	require.NoError(t, s.Reload(context.Background()))

	got := s.jobs[job.ID]
	require.NotNil(t, got)
	assert.Equal(t, "*/5 * * * *", got.Config.CronExpression)
	assert.NotEqual(t, oldCronID, got.CronID)
	assert.True(t, got.Running, "a run in progress stays marked as running")
	assert.Equal(t, lastRun, got.LastRun)

	entries := s.cron.Entries()
	require.Len(t, entries, 1, "the old cron entry is removed")
	assert.Equal(t, got.CronID, entries[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_ReplacesJobWhoseConfigChanged(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	oldCronID := s.jobs[job.ID].CronID

	changed := discoveryJob("sweep", "192.168.0.0/24")
	changed.ID = job.ID
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(changed))

	require.NoError(t, s.Reload(context.Background()))

	assert.NotEqual(t, oldCronID, s.jobs[job.ID].CronID)
	assert.JSONEq(t, string(changed.Config), string(s.jobs[job.ID].Config.Config))
	assert.Len(t, s.cron.Entries(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_KeepsOldEntryWhenNewOneIsRejected(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	oldCronID := s.jobs[job.ID].CronID

	broken := *job
	broken.Config = db.JSONB(`not-json`)
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(&broken))

	require.NoError(t, s.Reload(context.Background()))

	require.Contains(t, s.jobs, job.ID)
	assert.Equal(t, oldCronID, s.jobs[job.ID].CronID)
	assert.Len(t, s.cron.Entries(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_QueryError_KeepsRegisteredJobs(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	queryErr := errors.New("connection refused")
	mock.ExpectQuery("SELECT").WillReturnError(queryErr)

	err := s.Reload(context.Background())

	require.ErrorIs(t, err, queryErr)
	assert.Contains(t, s.jobs, job.ID)
	assert.Len(t, s.cron.Entries(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_UnreadableRow_DropsNothing(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)

	// The only row cannot be scanned, so it is unknown whether "sweep" is
	// still enabled; it must stay registered.
	rows := sqlmock.NewRows(scheduledJobCols).
		AddRow("not-a-uuid", "sweep", db.ScheduledJobTypeDiscovery, hourlyCron,
			[]byte(`{}`), true, nil, nil, time.Now())
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	err := s.Reload(context.Background())

	require.ErrorContains(t, err, "1 scheduled jobs could not be read")
	assert.Contains(t, s.jobs, job.ID)
	assert.Len(t, s.cron.Entries(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_AfterStop_DoesNothing(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	s.cron.Start()
	s.Stop()

	require.NoError(t, s.Reload(context.Background()))
	assert.Contains(t, s.jobs, job.ID, "a stopped scheduler is left as it was")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_RegistersScanAndSmartScanJobs(t *testing.T) {
	scanCfg, _ := json.Marshal(ScanJobConfig{LiveHostsOnly: true})
	smartCfg, _ := json.Marshal(SmartScanJobConfig{})
	scan := &db.ScheduledJob{
		ID: uuid.New(), Name: "scan", Type: db.ScheduledJobTypeScan,
		CronExpression: hourlyCron, Config: db.JSONB(scanCfg), Enabled: true,
	}
	smart := &db.ScheduledJob{
		ID: uuid.New(), Name: "smart", Type: db.ScheduledJobTypeSmartScan,
		CronExpression: hourlyCron, Config: db.JSONB(smartCfg), Enabled: true,
	}
	s, mock := runningScheduler(t)
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(scan, smart))

	require.NoError(t, s.Reload(context.Background()))

	assert.Contains(t, s.jobs, scan.ID)
	assert.Contains(t, s.jobs, smart.ID)
	assert.Len(t, s.cron.Entries(), 2)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A job disabled while it runs must not be able to start a second, overlapping
// run when it is enabled again before the first one ends.
func TestReload_DisableAndEnableDuringRun_KeepsOverlapGuard(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	_, started := s.prepareJobExecution(job.ID)
	require.True(t, started)

	// Disabled mid-run: no cron entry, cannot start, but still known.
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows())
	require.NoError(t, s.Reload(context.Background()))
	assert.Empty(t, s.cron.Entries())
	require.Contains(t, s.jobs, job.ID)
	assert.True(t, s.jobs[job.ID].Running)
	assert.True(t, s.calculateNextRun(job.ID, time.Now()).IsZero(), "a dropped job has no next run")

	// A second reload while it is still dropped changes nothing.
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows())
	require.NoError(t, s.Reload(context.Background()))
	require.Contains(t, s.jobs, job.ID)

	// Enabled again while the first run is still going.
	mock.ExpectQuery("SELECT").WillReturnRows(jobRows(job))
	require.NoError(t, s.Reload(context.Background()))
	require.Len(t, s.cron.Entries(), 1)
	_, startedAgain := s.prepareJobExecution(job.ID)
	assert.False(t, startedAgain, "the run in progress must block a second one")

	// Once the first run ends the job can run again.
	s.cleanupJobExecution(job.ID)
	require.Contains(t, s.jobs, job.ID)
	_, startedAfter := s.prepareJobExecution(job.ID)
	assert.True(t, startedAfter)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReload_JobDroppedDuringRun_IsForgottenWhenTheRunEnds(t *testing.T) {
	job := discoveryJob("sweep", "10.0.0.0/24")
	s, mock := runningScheduler(t, job)
	_, started := s.prepareJobExecution(job.ID)
	require.True(t, started)

	mock.ExpectQuery("SELECT").WillReturnRows(jobRows())
	require.NoError(t, s.Reload(context.Background()))

	_, startedAgain := s.prepareJobExecution(job.ID)
	assert.False(t, startedAgain, "a dropped job must not start")

	s.cleanupJobExecution(job.ID)
	assert.NotContains(t, s.jobs, job.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}
