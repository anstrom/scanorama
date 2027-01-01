package scheduler

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ─────────────────────────────────────────────────────────────────────────────
// addJobToCronScheduler
// ─────────────────────────────────────────────────────────────────────────────

func TestAddJobToCronScheduler_UnknownType_ReturnsError(t *testing.T) {
	s := NewScheduler(nil, nil, nil)

	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "unknown",
		Type:           "unknown-type",
		CronExpression: "0 * * * *",
		Config:         db.JSONB(`{}`),
	}

	_, err := s.addJobToCronScheduler(job)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown job type")
}

func TestAddJobToCronScheduler_InvalidConfig_ReturnsError(t *testing.T) {
	tests := []struct {
		jobType string
		wantErr string
	}{
		{db.ScheduledJobTypeDiscovery, "failed to unmarshal discovery config"},
		{db.ScheduledJobTypeScan, "failed to unmarshal scan config"},
		{db.ScheduledJobTypeSmartScan, "failed to unmarshal smart scan config"},
	}
	for _, tt := range tests {
		t.Run(tt.jobType, func(t *testing.T) {
			s := NewScheduler(nil, nil, nil)

			_, err := s.addJobToCronScheduler(&db.ScheduledJob{
				ID:             uuid.New(),
				Name:           "bad-config",
				Type:           tt.jobType,
				CronExpression: "0 * * * *",
				Config:         db.JSONB(`not-valid-json{{{`),
			})
			require.ErrorContains(t, err, tt.wantErr)
			assert.Empty(t, s.cron.Entries(), "a rejected job must not be registered")
		})
	}
}

func TestAddJobToCronScheduler_DiscoveryType_Succeeds(t *testing.T) {
	s := NewScheduler(nil, nil, nil)

	cfgJSON, _ := json.Marshal(DiscoveryJobConfig{Network: "10.0.0.0/8", Method: "ping"})
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "disc",
		Type:           db.ScheduledJobTypeDiscovery,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(cfgJSON),
	}

	cronID, err := s.addJobToCronScheduler(job)
	require.NoError(t, err)
	assert.NotZero(t, cronID)
}

func TestAddJobToCronScheduler_ScanType_Succeeds(t *testing.T) {
	s := NewScheduler(nil, nil, nil)

	cfgJSON, _ := json.Marshal(ScanJobConfig{LiveHostsOnly: true})
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "scan",
		Type:           db.ScheduledJobTypeScan,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(cfgJSON),
	}

	cronID, err := s.addJobToCronScheduler(job)
	require.NoError(t, err)
	assert.NotZero(t, cronID)
}

// ─────────────────────────────────────────────────────────────────────────────
// loadScheduledJobs — processRow error (logged+continued) and rows.Err
// ─────────────────────────────────────────────────────────────────────────────

func TestLoadScheduledJobs_ProcessRowError_ContinuesOtherRows(t *testing.T) {
	database, mock := newMockDB(t)

	cols := []string{
		"id", "name", "type", "cron_expression",
		"config", "enabled", "last_run", "next_run", "created_at",
	}
	now := time.Now()
	goodID := uuid.New()
	badID := uuid.New()

	// Row 1: bad config JSON so addJobToCronScheduler fails → error logged, continued.
	// Row 2: good discovery job.
	goodCfg, _ := json.Marshal(DiscoveryJobConfig{Network: "10.0.0.0/8", Method: "ping"})

	rows := sqlmock.NewRows(cols).
		AddRow(
			badID, "bad-job", db.ScheduledJobTypeDiscovery, "0 * * * *",
			[]byte(`not-json`), true, nil, nil, now,
		).
		AddRow(
			goodID, "good-job", db.ScheduledJobTypeDiscovery, "0 * * * *",
			goodCfg, true, nil, nil, now,
		)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:   database,
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		ctx:  ctx,
		cron: newCron(),
	}

	err := s.loadScheduledJobs()
	// loadScheduledJobs always returns nil (errors are logged+skipped).
	assert.NoError(t, err)

	// The good job should be registered; bad one should be absent.
	s.mu.RLock()
	_, goodExists := s.jobs[goodID]
	_, badExists := s.jobs[badID]
	s.mu.RUnlock()

	assert.True(t, goodExists, "good job must be loaded despite earlier row error")
	assert.False(t, badExists, "bad job must be skipped")
}

func TestLoadScheduledJobs_ScanError_ContinuesOtherRows(t *testing.T) {
	database, mock := newMockDB(t)

	cols := []string{
		"id", "name", "type", "cron_expression",
		"config", "enabled", "last_run", "next_run", "created_at",
	}
	now := time.Now()
	goodID := uuid.New()

	goodCfg, _ := json.Marshal(ScanJobConfig{LiveHostsOnly: false})

	// First row deliberately has wrong column count to force a scan error.
	// We do this by using a different Rows set: one column only.
	// Actually sqlmock applies the same columns to all rows; instead we use
	// the standard column count but supply a value that can't Scan into uuid.UUID.
	rows := sqlmock.NewRows(cols).
		AddRow(
			"not-a-uuid", "bad-scan-row", db.ScheduledJobTypeScan, "0 * * * *",
			goodCfg, true, nil, nil, now,
		).
		AddRow(
			goodID, "good-scan-job", db.ScheduledJobTypeScan, "0 * * * *",
			goodCfg, true, nil, nil, now,
		)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:   database,
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		ctx:  ctx,
		cron: newCron(),
	}

	err := s.loadScheduledJobs()
	assert.NoError(t, err)

	s.mu.RLock()
	_, goodExists := s.jobs[goodID]
	s.mu.RUnlock()
	assert.True(t, goodExists, "good job must still be loaded after a bad row")
}

// ─────────────────────────────────────────────────────────────────────────────
// addJobToCron — cron.AddFunc error (invalid cron expression after save)
// ─────────────────────────────────────────────────────────────────────────────

func TestAddJobToCron_InvalidCronExpr_ReturnsError(t *testing.T) {
	s := &Scheduler{
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		cron: newCron(),
	}

	nextRun := time.Now().Add(time.Hour)
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "bad-cron",
		Type:           db.ScheduledJobTypeScan,
		CronExpression: "NOT A VALID CRON",
		Config:         db.JSONB(`{}`),
		NextRun:        &nextRun,
	}

	err := s.addJobToCron("NOT A VALID CRON", job, func() {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to add cron job")
}

// ─────────────────────────────────────────────────────────────────────────────
// createScheduledJob — invalid cron expression
// ─────────────────────────────────────────────────────────────────────────────

func TestCreateScheduledJob_InvalidCronExpression(t *testing.T) {
	database, _ := newMockDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:   database,
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		ctx:  ctx,
		cron: newCron(),
	}

	_, err := s.createScheduledJob(ctx, "name", "INVALID CRON", db.ScheduledJobTypeScan, &ScanJobConfig{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid cron expression")
}

// ─────────────────────────────────────────────────────────────────────────────
// newCron helper
// ─────────────────────────────────────────────────────────────────────────────

// newCron returns a fresh *cron.Cron, matching the one used inside NewScheduler.
func newCron() *cron.Cron {
	return cron.New()
}
