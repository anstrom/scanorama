package scheduler

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
)

// ─────────────────────────────────────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────────────────────────────────────

// newMockDB returns a *db.DB backed by sqlmock and the mock controller.
func newMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, mock
}

// newMockProfileManager returns a *profiles.Manager wired to sqlmock.
func newMockProfileManager(t *testing.T) (*profiles.Manager, sqlmock.Sqlmock) {
	t.Helper()
	database, mock := newMockDB(t)
	return profiles.NewManager(database), mock
}

// hostWithIP builds a minimal *db.Host with the given dotted-decimal IP.
func hostWithIP(ip string) *db.Host {
	h := &db.Host{ID: uuid.New()}
	h.IPAddress.IP = net.ParseIP(ip)
	return h
}

// schedulerWithJob is a convenience function that creates a bare *Scheduler
// (no real DB/discovery/profiles) and registers one enabled, not-running job
// in memory. It returns the scheduler and the job ID.
func schedulerWithJob(t *testing.T, enabled bool) (*Scheduler, uuid.UUID) {
	t.Helper()
	s := &Scheduler{
		jobs:               make(map[uuid.UUID]*ScheduledJob),
		mu:                 sync.RWMutex{},
		maxConcurrentScans: defaultMaxConcurrentScans,
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx = ctx
	s.cancel = cancel
	t.Cleanup(cancel)

	jobID := uuid.New()
	cfgJSON, _ := json.Marshal(ScanJobConfig{LiveHostsOnly: false})
	s.jobs[jobID] = &ScheduledJob{
		ID: jobID,
		Config: &db.ScheduledJob{
			ID:             jobID,
			Name:           "test-job",
			Type:           db.ScheduledJobTypeScan,
			CronExpression: "0 * * * *",
			Enabled:        enabled,
			Config:         db.JSONB(cfgJSON),
		},
		Running: false,
	}
	return s, jobID
}

// sampleScanProfile returns a minimal *db.ScanProfile for use in tests.
func sampleScanProfile(id string) *db.ScanProfile {
	return &db.ScanProfile{
		ID:       id,
		Name:     "test-profile",
		Ports:    "22,80",
		ScanType: db.ScanTypeConnect,
		Timing:   db.ScanTimingNormal,
		OSFamily: pq.StringArray{"linux"},
	}
}

// expectRunRecorded expects the UPDATE that records a run of a scheduled job
// with status (db.ScheduledRunSuccess, ScheduledRunFailed or ScheduledRunSkipped).
func expectRunRecorded(mock sqlmock.Sqlmock, status string) *sqlmock.ExpectedExec {
	return mock.ExpectExec("UPDATE scheduled_jobs SET last_run").WithArgs(
		sqlmock.AnyArg(), sqlmock.AnyArg(), status, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg())
}
