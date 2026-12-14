package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ─────────────────────────────────────────────────────────────────────────────
// executeDiscoveryJob
// ─────────────────────────────────────────────────────────────────────────────

func TestExecuteDiscoveryJob_NotFound_IsNoOp(t *testing.T) {
	s := &Scheduler{
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
	}
	// Call with an ID that does not exist in the map — must not panic.
	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(uuid.New(), DiscoveryJobConfig{})
	})
}

func TestExecuteDiscoveryJob_DisabledJob_IsNoOp(t *testing.T) {
	s := &Scheduler{
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
	}
	jobID := uuid.New()
	cfgJSON, _ := json.Marshal(DiscoveryJobConfig{Network: "10.0.0.0/8"})
	s.jobs[jobID] = &ScheduledJob{
		ID: jobID,
		Config: &db.ScheduledJob{
			ID:      jobID,
			Name:    "disabled",
			Enabled: false,
			Config:  db.JSONB(cfgJSON),
		},
		Running: false,
	}

	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(jobID, DiscoveryJobConfig{Network: "10.0.0.0/8"})
	})

	// Job must still not be running.
	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.False(t, running)
}

func TestExecuteDiscoveryJob_AlreadyRunning_SkipsExecution(t *testing.T) {
	s := &Scheduler{
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
	}
	jobID := uuid.New()
	cfgJSON, _ := json.Marshal(DiscoveryJobConfig{Network: "10.0.0.0/8"})
	s.jobs[jobID] = &ScheduledJob{
		ID: jobID,
		Config: &db.ScheduledJob{
			ID:      jobID,
			Name:    "already-running",
			Enabled: true,
			Config:  db.JSONB(cfgJSON),
		},
		Running: true, // already running
	}

	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(jobID, DiscoveryJobConfig{Network: "10.0.0.0/8"})
	})

	// Running flag must still be true (we did not touch it).
	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.True(t, running, "already-running job must remain marked as running")
}

// TestExecuteDiscoveryJob_NilDiscovery_UpdatesLastRunAndLogs tests the normal
// execution path when the discovery engine is nil (Discover returns an error).
// The job must be marked not-running and updateJobLastRun must be attempted.
func TestExecuteDiscoveryJob_NilDiscovery_RunsAndCleansUp(t *testing.T) {
	database, mock := newMockDB(t)

	// 192.168.0.0/24 is not a registered network, so discovery may run.
	mock.ExpectQuery(`SELECT is_active, scan_enabled FROM networks WHERE cidr = network`).
		WithArgs("192.168.0.0/24").
		WillReturnError(sql.ErrNoRows)
	// Expect the UPDATE scheduled_jobs SET last_run … call.
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:        database,
		jobs:      make(map[uuid.UUID]*ScheduledJob),
		mu:        sync.RWMutex{},
		ctx:       ctx,
		cancel:    cancel,
		discovery: nil, // will cause Discover to panic/nil-deref → recovered
	}

	jobID := uuid.New()
	cfgJSON, _ := json.Marshal(DiscoveryJobConfig{
		Network: "192.168.0.0/24", Method: "ping", Timeout: 5, Concurrency: 1,
	})
	s.jobs[jobID] = &ScheduledJob{
		ID: jobID,
		Config: &db.ScheduledJob{
			ID:             jobID,
			Name:           "nil-discovery",
			CronExpression: "0 * * * *",
			Enabled:        true,
			Config:         db.JSONB(cfgJSON),
		},
		Running: false,
	}

	// With a nil discovery engine, Discover will nil-pointer panic.
	// The outer defer recover in executeDiscoveryJob must catch it and mark
	// Running = false.
	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(jobID, DiscoveryJobConfig{
			Network:     "192.168.0.0/24",
			Method:      "ping",
			Timeout:     5,
			Concurrency: 1,
		})
	})

	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.False(t, running, "job must be marked not-running after execution")
}

// ─────────────────────────────────────────────────────────────────────────────
// addDiscoveryJobToCron — unmarshal error path
// ─────────────────────────────────────────────────────────────────────────────

func TestAddDiscoveryJobToCron_UnmarshalError(t *testing.T) {
	s := NewScheduler(nil, nil, nil)

	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "bad-disc",
		Type:           db.ScheduledJobTypeDiscovery,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(`not-valid-json{{{`),
	}

	_, err := s.addDiscoveryJobToCron(job)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal discovery config")
}

// ─────────────────────────────────────────────────────────────────────────────
// AddDiscoveryJob — createScheduledJob error (DB save fails)
// ─────────────────────────────────────────────────────────────────────────────

func TestAddDiscoveryJob_CreateScheduledJobError(t *testing.T) {
	database, mock := newMockDB(t)

	mock.ExpectExec("INSERT INTO scheduled_jobs").
		WillReturnError(errors.New("insert failed"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:   database,
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		ctx:  ctx,
		cron: newCron(),
	}

	err := s.AddDiscoveryJob(ctx, "test", "0 * * * *", DiscoveryJobConfig{
		Network: "10.0.0.0/8",
		Method:  "ping",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save scheduled job")
}
