package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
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
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	var logs bytes.Buffer
	prevOutput := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOutput) })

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
	assert.Contains(t, logs.String(),
		"Discovery job 'nightly-discovery' skipped: network "+cidr+" already has a discovery job running")
	assert.NotContains(t, logs.String(), "failed")
	assert.False(t, s.jobs[jobID].Running, "the schedule is free to run on its next tick")
}
