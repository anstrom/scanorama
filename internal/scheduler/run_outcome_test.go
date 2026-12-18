package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

func TestGateOutcome(t *testing.T) {
	gated := fmt.Errorf("network x is disabled: %w", errNetworkGated)
	assert.Equal(t, runSkipped(), gateOutcome(gated))
	boom := errors.New("boom")
	assert.Equal(t, runFailed(boom), gateOutcome(boom))
}

func TestNetworkLookupError(t *testing.T) {
	gone := networkLookupError("n1", sql.ErrNoRows)
	assert.ErrorIs(t, gone, errNetworkGated, "a deleted network gates the run off")
	broken := networkLookupError("n1", errors.New("connection reset"))
	assert.NotErrorIs(t, broken, errNetworkGated, "a failed lookup fails the run")
	assert.Contains(t, broken.Error(), "connection reset")
}

func TestDiscoveryWaitOutcome(t *testing.T) {
	assert.Equal(t, runSkipped(), discoveryWaitOutcome(context.Canceled), "a stopping scheduler skips the run")
	failed := errors.New("discovery job failed")
	assert.Equal(t, runFailed(failed), discoveryWaitOutcome(failed))
}

func TestDiscoveryWaitTimeout(t *testing.T) {
	assert.Equal(t, discoverFirstTimeout, discoveryWaitTimeout(DiscoveryJobConfig{}))
	assert.Equal(t, discoverFirstTimeout, discoveryWaitTimeout(DiscoveryJobConfig{Timeout: 60}))
	assert.Equal(t, time.Hour+discoveryWaitMargin, discoveryWaitTimeout(DiscoveryJobConfig{Timeout: 3600}))
}

func TestHostScanOutcome(t *testing.T) {
	assert.Equal(t, runSucceeded(), hostScanOutcome(3, 3, 0))
	assert.Equal(t, runSucceeded(), hostScanOutcome(0, 0, 0), "nothing to scan is not a failure")

	partial := hostScanOutcome(3, 2, 1)
	assert.Equal(t, db.ScheduledRunFailed, partial.status)
	require.Error(t, partial.err)
	assert.Equal(t, "1 of 3 host scans failed", partial.err.Error())

	none := hostScanOutcome(2, 0, 0)
	assert.Equal(t, db.ScheduledRunFailed, none.status)
	assert.Equal(t, "none of 2 hosts could be scanned", none.err.Error())
}

// A smart scan run whose batch fails is recorded as failed, with its error.
func TestExecuteSmartScanJob_RecordsAFailedRun(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), db.ScheduledRunFailed, sqlmock.AnyArg(),
			"queue is down", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.smartScan = &mockSmartScanBatcher{
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) {
			return nil, errors.New("queue is down")
		},
	}

	s.executeSmartScanJob(jobID, SmartScanJobConfig{})

	assert.NoError(t, mock.ExpectationsWereMet())
}

// A scan run that panics is still recorded, as failed.
func TestExecuteScanJob_RecordsAPanickedRunAsFailed(t *testing.T) {
	database, mock := newMockDB(t)
	// The run's CIDR is no registered network, so discovery may run.
	mock.ExpectQuery(cidrFlagsQuery).WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}))
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), db.ScheduledRunFailed, sqlmock.AnyArg(),
			errRunAborted.Error(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.discovery = &fakeDiscoverer{discoverPanics: true}

	assert.NotPanics(t, func() {
		s.executeScanJob(jobID, &ScanJobConfig{Networks: []string{"10.30.0.0/24"}, DiscoverFirst: true})
	})
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A scheduled discovery is recorded with the outcome of its discovery job,
// once the job has finished, not when it was started.
func TestExecuteDiscoveryJob_RecordsTheJobsOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		discoverErr, waitErr error
		status, lastError    string
	}{
		"completed": {status: db.ScheduledRunSuccess},
		"job failed": {
			waitErr: errors.New("discovery job failed"), status: db.ScheduledRunFailed,
			lastError: "discovery job failed",
		},
		"did not start": {
			discoverErr: errors.New("bad network"), status: db.ScheduledRunFailed, lastError: "bad network",
		},
		"already running": {discoverErr: db.ErrDiscoveryAlreadyRunning, status: db.ScheduledRunSkipped},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			// The raw CIDR is no registered network, so discovery may run.
			mock.ExpectQuery(cidrFlagsQuery).WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}))
			var lastError any
			if tc.lastError != "" {
				lastError = tc.lastError
			}
			mock.ExpectExec("UPDATE scheduled_jobs SET last_run").
				WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), tc.status, sqlmock.AnyArg(), lastError, sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))

			fake := &fakeDiscoverer{discoverErr: tc.discoverErr, waitErr: tc.waitErr}
			s, jobID := schedulerWithJob(t, true)
			s.db = database
			s.discovery = fake

			s.executeDiscoveryJob(jobID, DiscoveryJobConfig{Network: "10.31.0.0/24", Method: "ping"})

			if tc.discoverErr == nil {
				assert.Equal(t, []string{"discover", "wait"}, fake.calls, "the run waits for its job")
				assert.Equal(t, discoverFirstTimeout, fake.timeout)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A discovery run its network does not allow is recorded as skipped; one
// whose network cannot be looked up as failed.
func TestExecuteDiscoveryJob_RecordsAGatedRun(t *testing.T) {
	for name, tc := range map[string]struct {
		lookupErr error
		active    bool
		status    string
	}{
		"discovery disabled": {status: db.ScheduledRunSkipped},
		"network deleted":    {lookupErr: sql.ErrNoRows, status: db.ScheduledRunSkipped},
		"lookup failed":      {lookupErr: errors.New("connection reset"), status: db.ScheduledRunFailed},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			networkID := "6f1c1d3e-0000-4000-8000-000000000001"
			q := mock.ExpectQuery(discoveryTargetQuery).WithArgs(networkID)
			if tc.lookupErr != nil {
				q.WillReturnError(tc.lookupErr)
			} else {
				q.WillReturnRows(sqlmock.NewRows([]string{"cidr", "discovery_method", "is_active"}).
					AddRow("10.32.0.0/24", "arp", tc.active))
			}
			expectRunRecorded(mock, tc.status).WillReturnResult(sqlmock.NewResult(0, 1))

			fake := &fakeDiscoverer{}
			s, jobID := schedulerWithJob(t, true)
			s.db = database
			s.discovery = fake

			s.executeDiscoveryJob(jobID, DiscoveryJobConfig{NetworkID: networkID})

			assert.Empty(t, fake.calls, "a gated-off run never starts discovery")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A scan run whose network was deleted is skipped; one whose network lookup
// fails is a failure with the error recorded.
func TestExecuteScanJob_NetworkLookupOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		lookupErr error
		status    string
	}{
		"network deleted": {lookupErr: sql.ErrNoRows, status: db.ScheduledRunSkipped},
		"lookup failed":   {lookupErr: errors.New("connection reset"), status: db.ScheduledRunFailed},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			networkID := "6f1c1d3e-0000-4000-8000-000000000002"
			mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).WillReturnError(tc.lookupErr)
			expectRunRecorded(mock, tc.status).WillReturnResult(sqlmock.NewResult(0, 1))

			s, jobID := schedulerWithJob(t, true)
			s.db = database

			s.executeScanJob(jobID, &ScanJobConfig{NetworkID: networkID})

			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
