package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/logging"
)

// A scheduled discovery on a network whose discovery is still running is
// skipped: the database refuses the second running job and the scheduler
// logs a skip rather than a failure (#1307).
func TestExecuteDiscoveryJob_SkipsNetworkWithRunningDiscovery(t *testing.T) {
	database, mock := newMockDB(t)

	const cidr = "192.168.7.0/24"
	networkID := uuid.New()
	mock.ExpectQuery(`SELECT is_active, scan_enabled FROM networks WHERE cidr = network`).
		WithArgs(cidr).
		WillReturnError(sql.ErrNoRows)
	// The engine inserts its job as running; the partial unique index on
	// running jobs per network refuses it.
	mock.ExpectExec(`INSERT INTO discovery_jobs`).
		WillReturnError(&pq.Error{
			Code:       "23505",
			Message:    "duplicate key value violates unique constraint",
			Constraint: "idx_discovery_jobs_one_running_per_network",
		})
	expectRunRecorded(mock, db.ScheduledRunSkipped).
		WillReturnResult(sqlmock.NewResult(0, 1))

	logs := captureLogs(t, logging.LevelDebug)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Scheduler{
		db:        database,
		jobs:      make(map[uuid.UUID]*ScheduledJob),
		ctx:       ctx,
		cancel:    cancel,
		discovery: discovery.NewEngine(database),
		mu:        sync.RWMutex{},
	}

	jobID := uuid.New()
	config := DiscoveryJobConfig{Network: cidr, NetworkID: networkID.String(), Method: "ping"}
	cfgJSON, err := json.Marshal(config)
	require.NoError(t, err)
	s.jobs[jobID] = &ScheduledJob{
		ID: jobID,
		Config: &db.ScheduledJob{
			ID:             jobID,
			Name:           "nightly-discovery",
			CronExpression: "0 * * * *",
			Enabled:        true,
			Config:         db.JSONB(cfgJSON),
		},
	}

	s.executeDiscoveryJob(jobID, config)

	require.NoError(t, mock.ExpectationsWereMet(), "no discovery may run after the refused insert")
	entries := logs()
	skip := findLog(t, entries, "Discovery job skipped: the network already has a discovery running")
	assert.Equal(t, "WARN", skip["level"])
	assert.Equal(t, "nightly-discovery", skip["schedule"])
	assert.Equal(t, cidr, skip["network"])
	for _, entry := range entries {
		assert.NotEqual(t, "ERROR", entry["level"], entry["msg"])
	}
	assert.False(t, s.jobs[jobID].Running, "the schedule is free to run on its next tick")
}
