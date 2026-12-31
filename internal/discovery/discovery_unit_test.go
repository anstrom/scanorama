// Package discovery provides network discovery functionality using nmap.
package discovery

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// ─── helpers ──────────────────────────────────────────────────────────────────

// newMockDB wraps a go-sqlmock connection in the application's *db.DB type.
func newMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	rawDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })
	return &db.DB{DB: sqlx.NewDb(rawDB, "sqlmock")}, mock
}

// newEngine returns an Engine wired to a mock DB plus the mock handle.
func newEngine(t *testing.T) (*Engine, sqlmock.Sqlmock) {
	t.Helper()
	database, mock := newMockDB(t)
	return NewEngine(database), mock
}

// mustParseCIDR parses a CIDR string and panics on error (test helper only).
func mustParseCIDR(cidr string) net.IPNet {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(fmt.Sprintf("mustParseCIDR(%q): %v", cidr, err))
	}
	return *ipnet
}

// discoverJobInsertMatcher matches any INSERT … discovery_jobs query.
const discoverJobInsert = `INSERT INTO discovery_jobs`

// expectRunStart expects the stamp of the job's started_at that every sweep
// begins with.
func expectRunStart(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`UPDATE discovery_jobs SET started_at`).WillReturnResult(sqlmock.NewResult(0, 1))
}

// stubBackgroundRun keeps the discovery that Discover starts in the
// background off the network: nmap is stubbed to fail, and the returned func
// waits until the run has saved the failed job, so it cannot outlive the
// test. Call it after expecting Discover's own insert.
func stubBackgroundRun(t *testing.T, mock sqlmock.Sqlmock) (wait func()) {
	t.Helper()
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		return nil, nil, errors.New("stubbed nmap failure")
	})
	expectRunStart(mock)
	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			db.DiscoveryJobStatusFailed, sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg(),
			false).
		WillReturnResult(sqlmock.NewResult(1, 1))
	return func() {
		t.Helper()
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil },
			5*time.Second, 10*time.Millisecond, "the background discovery never finished")
	}
}

// ─── Discover — validation / error paths ──────────────────────────────────────

func TestDiscover_NoNetworkSpecified_ReturnsError(t *testing.T) {
	engine := NewEngine(nil)
	cfg := &Config{} // neither Network nor Networks set

	job, err := engine.Discover(context.Background(), cfg)
	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "no network specified")
}

func TestDiscover_UsesNetworksSlice_WhenNetworkEmpty(t *testing.T) {
	// When Config.Network is "" but Config.Networks has an entry the first
	// entry should be used. We test the validation branch that fires before
	// any DB call (oversized network).
	engine := NewEngine(nil)
	cfg := &Config{Networks: []string{"10.0.0.0/8"}} // too large (/8 < /16 limit)

	job, err := engine.Discover(context.Background(), cfg)
	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "network size too large")
}

func TestDiscover_InvalidCIDR_ReturnsError(t *testing.T) {
	engine := NewEngine(nil)
	cfg := &Config{Network: "not-a-cidr"}

	job, err := engine.Discover(context.Background(), cfg)
	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "invalid network CIDR")
}

func TestDiscover_NetworkTooLarge_ReturnsError(t *testing.T) {
	engine := NewEngine(nil)
	// /15 is larger than the allowed /16 maximum.
	cfg := &Config{Network: "10.0.0.0/15"}

	job, err := engine.Discover(context.Background(), cfg)
	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "network size too large")
}

func TestDiscover_ExactlyAtLimit_Accepted(t *testing.T) {
	// /16 is exactly at the limit — validation should pass (DB will be called).
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{Network: "10.0.0.0/16", Method: "tcp"}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, job)
	wait()
}

func TestDiscover_ValidSmallNetwork_StartsJob(t *testing.T) {
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{Network: "192.168.1.0/24", Method: "tcp"}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, db.DiscoveryJobStatusRunning, job.Status)
	assert.Equal(t, "tcp", job.Method)
	wait()
}

func TestDiscover_BackgroundRunDoesNotChangeReturnedJob(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		return nil, nil, fmt.Errorf("nmap failed")
	})
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), nil, "192.168.1.0/30", "tcp", db.DiscoveryJobStatusRunning,
			sqlmock.AnyArg(), nil, 0, 0, nil, false, false).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), nil, "192.168.1.0/30", "tcp", db.DiscoveryJobStatusFailed,
			sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg(), false).
		WillReturnResult(sqlmock.NewResult(1, 1))

	job, err := engine.Discover(context.Background(), &Config{Network: "192.168.1.0/30", Method: "tcp"})
	require.NoError(t, err)

	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil },
		5*time.Second, 10*time.Millisecond, "the background run never saved the failed job")
	assert.Equal(t, db.DiscoveryJobStatusRunning, job.Status, "the returned job is the one Discover saved")
	assert.Nil(t, job.CompletedAt)
}

func TestDiscover_DBFailure_ReturnsError(t *testing.T) {
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnError(fmt.Errorf("connection refused"))

	cfg := &Config{Network: "192.168.1.0/24", Method: "tcp"}
	job, err := engine.Discover(context.Background(), cfg)
	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "failed to save discovery job")
	engine.runs.active.Range(func(id, _ any) bool {
		t.Errorf("failed insert leaked run %v", id)
		return true
	})
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscover_SingleHostNetwork_Accepted(t *testing.T) {
	// /32 (single host) is valid.
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{Network: "192.168.1.1/32", Method: "ping"}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, job)
	wait()
}

func TestDiscover_JobHasUUID(t *testing.T) {
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{Network: "10.0.0.0/24", Method: "tcp"}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.NotEqual(t, uuid.Nil, job.ID, "returned job should have a non-zero UUID")
	wait()
}

func TestDiscover_PrefersSingleNetworkField(t *testing.T) {
	// Config.Network takes precedence over Config.Networks.
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{
		Network:  "192.168.2.0/24",
		Networks: []string{"10.0.0.0/8"}, // would fail validation if used
		Method:   "tcp",
	}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err, "Config.Network should be chosen, not the oversized Networks[0]")
	require.NotNil(t, job)
	wait()
}

func TestDiscover_PropagatesNetworkID(t *testing.T) {
	// Config.NetworkID must be copied onto the returned db.DiscoveryJob.
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	networkID := uuid.New()
	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))
	wait := stubBackgroundRun(t, mock)

	cfg := &Config{
		Network:   "192.168.3.0/24",
		NetworkID: &networkID,
		Method:    "tcp",
	}
	job, err := engine.Discover(context.Background(), cfg)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.NotNil(t, job.NetworkID, "NetworkID should be propagated from config to the job struct")
	assert.Equal(t, networkID, *job.NetworkID)
	wait()
}

// ─── saveDiscoveryJob ──────────────────────────────────────────────────────────

func TestSaveDiscoveryJob_Success(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	job := &db.DiscoveryJob{
		ID:              uuid.New(),
		Network:         db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/24")},
		Method:          "tcp",
		Status:          db.DiscoveryJobStatusRunning,
		CreatedAt:       time.Now(),
		HostsDiscovered: 0,
		HostsResponsive: 0,
	}

	err := engine.saveDiscoveryJob(ctx, job)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveryJob_DBError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnError(fmt.Errorf("disk full"))

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	err := engine.saveDiscoveryJob(ctx, job)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
}

func TestSaveDiscoveryJob_WithCompletedAt(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	now := time.Now()
	job := &db.DiscoveryJob{
		ID:              uuid.New(),
		Network:         db.NetworkAddr{IPNet: mustParseCIDR("172.16.0.0/24")},
		Method:          "ping",
		Status:          db.DiscoveryJobStatusCompleted,
		CreatedAt:       now.Add(-5 * time.Minute),
		CompletedAt:     &now,
		HostsDiscovered: 42,
		HostsResponsive: 38,
	}

	err := engine.saveDiscoveryJob(ctx, job)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveryJob_FailedStatus(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.10.0.0/24")},
		Method:    "arp",
		Status:    db.DiscoveryJobStatusFailed,
		CreatedAt: time.Now(),
	}

	err := engine.saveDiscoveryJob(ctx, job)
	assert.NoError(t, err)
}

func TestSaveDiscoveryJob_WithNetworkID(t *testing.T) {
	// When NetworkID is non-nil it must appear as the second argument ($2) of
	// the INSERT so that the networks FK column is populated.
	engine, mock := newEngine(t)
	ctx := context.Background()

	networkID := uuid.New()
	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		NetworkID: &networkID,
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.0.2.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	// AnyArg() for all positions except network_id so we verify both the
	// argument count (9, not the old 8) and the UUID value itself.
	mock.ExpectExec(discoverJobInsert).
		WithArgs(
			sqlmock.AnyArg(), // $1 id
			&networkID,       // $2 network_id — must match the UUID we set
			sqlmock.AnyArg(), // $3 network
			sqlmock.AnyArg(), // $4 method
			sqlmock.AnyArg(), // $5 status
			sqlmock.AnyArg(), // $6 created_at
			sqlmock.AnyArg(), // $7 completed_at
			sqlmock.AnyArg(), // $8 hosts_discovered
			sqlmock.AnyArg(), // $9 hosts_responsive
			sqlmock.AnyArg(), // $10 error_message
			sqlmock.AnyArg(), // $11 unprivileged
			false,            // $12 remote
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := engine.saveDiscoveryJob(ctx, job)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveryJob_NilNetworkID(t *testing.T) {
	// When NetworkID is nil the second argument must be nil so that the
	// database/sql driver maps it to SQL NULL (preserving existing behavior).
	engine, mock := newEngine(t)
	ctx := context.Background()

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		NetworkID: nil,
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.0.3.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	mock.ExpectExec(discoverJobInsert).
		WithArgs(
			sqlmock.AnyArg(),  // $1 id
			(*uuid.UUID)(nil), // $2 network_id → SQL NULL
			sqlmock.AnyArg(),  // $3 network
			sqlmock.AnyArg(),  // $4 method
			sqlmock.AnyArg(),  // $5 status
			sqlmock.AnyArg(),  // $6 created_at
			sqlmock.AnyArg(),  // $7 completed_at
			sqlmock.AnyArg(),  // $8 hosts_discovered
			sqlmock.AnyArg(),  // $9 hosts_responsive
			sqlmock.AnyArg(),  // $10 error_message
			sqlmock.AnyArg(),  // $11 unprivileged
			false,             // $12 remote
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := engine.saveDiscoveryJob(ctx, job)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ─── finalizeDiscoveryJob ──────────────────────────────────────────────────────

func TestFinalizeDiscoveryJob_RunningBecomesCompleted(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("192.168.5.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	engine.finalizeDiscoveryJob(ctx, job)

	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	assert.NotNil(t, job.CompletedAt, "CompletedAt should be set after finalization")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFinalizeDiscoveryJob_AlreadyFailedStatusPreserved(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("192.168.6.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusFailed,
		CreatedAt: time.Now(),
	}

	engine.finalizeDiscoveryJob(ctx, job)

	// A failed job's status must not be overwritten with "completed".
	assert.Equal(t, db.DiscoveryJobStatusFailed, job.Status,
		"finalizeDiscoveryJob must not overwrite a failed status")
	assert.NotNil(t, job.CompletedAt)
}

func TestFinalizeDiscoveryJob_CancelledContextSkipsSave(t *testing.T) {
	engine, mock := newEngine(t)

	// Cancel the context immediately; saveDiscoveryJob should never be called.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.20.0.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	// No DB expectations — the function should return early when ctx is done.
	engine.finalizeDiscoveryJob(ctx, job)

	// The function returns without saving; no expectations means mock is satisfied.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFinalizeDiscoveryJob_DBErrorLogged(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnError(fmt.Errorf("network timeout"))

	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.30.0.0/24")},
		Method:    "tcp",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	// Should not panic even when the DB call fails.
	assert.NotPanics(t, func() {
		engine.finalizeDiscoveryJob(ctx, job)
	})
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFinalizeDiscoveryJob_SetsCompletedAtTimestamp(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	mock.ExpectExec(discoverJobInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	before := time.Now()
	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		Network:   db.NetworkAddr{IPNet: mustParseCIDR("10.40.0.0/24")},
		Method:    "ping",
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: before,
	}

	engine.finalizeDiscoveryJob(ctx, job)
	after := time.Now()

	require.NotNil(t, job.CompletedAt)
	assert.True(t, !job.CompletedAt.Before(before),
		"CompletedAt should be >= the time before finalization")
	assert.True(t, !job.CompletedAt.After(after),
		"CompletedAt should be <= the time after finalization")
}

// ─── WaitForCompletion ────────────────────────────────────────────────────────

func TestWaitForCompletion_Timeout(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	// Always return "running" so the function never exits the polling loop.
	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow(db.DiscoveryJobStatusRunning, nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	// Use a very short timeout so the test completes quickly.
	err := engine.WaitForCompletion(ctx, uuid.New(), 10*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not complete within")
}

// A canceled context (the scheduler stopping) ends the wait at once, rather
// than after the next poll interval or the full timeout.
func TestWaitForCompletion_ContextCanceled(t *testing.T) {
	engine, mock := newEngine(t)
	ctx, cancel := context.WithCancel(context.Background())

	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow(db.DiscoveryJobStatusRunning, nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := engine.WaitForCompletion(ctx, uuid.New(), time.Minute)

	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), time.Second, "the wait ends when the context does")
}

// The wait never sleeps past its deadline.
func TestWaitForCompletion_TimeoutIsPrompt(t *testing.T) {
	engine, mock := newEngine(t)
	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow(db.DiscoveryJobStatusRunning, nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	start := time.Now()
	err := engine.WaitForCompletion(context.Background(), uuid.New(), 50*time.Millisecond)

	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second, "not a full poll interval past the timeout")
}

func TestWaitForCompletion_CompletedImmediately(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow(db.DiscoveryJobStatusCompleted, nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	err := engine.WaitForCompletion(ctx, uuid.New(), 5*time.Second)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWaitForCompletion_FailedJob_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow(db.DiscoveryJobStatusFailed, nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	err := engine.WaitForCompletion(ctx, uuid.New(), 5*time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "discovery job failed")
}

func TestWaitForCompletion_UnknownStatus_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	rows := sqlmock.NewRows([]string{"status", "completed_at"}).
		AddRow("bogus_status", nil)
	mock.ExpectQuery(`SELECT status`).WillReturnRows(rows)

	err := engine.WaitForCompletion(ctx, uuid.New(), 5*time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown job status")
}

func TestWaitForCompletion_DBError_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	// Return a real DB error (not the sql.ErrNoRows sentinel).
	mock.ExpectQuery(`SELECT status`).
		WillReturnError(fmt.Errorf("connection lost"))

	err := engine.WaitForCompletion(ctx, uuid.New(), 5*time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to check job status")
}

func TestWaitForCompletion_ZeroTimeout_ReturnsTimeoutError(t *testing.T) {
	engine, _ := newEngine(t)
	ctx := context.Background()

	// A zero timeout means the deadline is already in the past before the
	// first iteration; the loop body is never entered.
	err := engine.WaitForCompletion(ctx, uuid.New(), 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not complete within")
}

// ─── saveDiscoveredHosts ───────────────────────────────────────────────────────

func TestSaveDiscoveredHosts_Empty_NoError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	err := engine.saveDiscoveredHosts(ctx, []Result{})
	assert.NoError(t, err)
	// No DB calls should have been made.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func expectRecordInsert(mock sqlmock.Sqlmock, ip string, withMAC bool) {
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs(ip).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	if withMAC {
		mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}))
	}
	mock.ExpectQuery(`INSERT INTO hosts`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New()))
	mock.ExpectExec(`INSERT INTO host_ip_history`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if withMAC {
		mock.ExpectExec(`INSERT INTO host_known_macs`).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	if withMAC {
		mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()
}

func expectRecordUpdate(mock sqlmock.Sqlmock, ip string, existingID uuid.UUID, withVendor bool) {
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs(ip).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(existingID, nil, false))
	if withVendor {
		expectCurrentSweep(mock)
	}
	mock.ExpectExec(`UPDATE hosts SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_ip_history`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func TestSaveDiscoveredHosts_NewHost_Inserted(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("192.168.1.50")
	expectRecordInsert(mock, "192.168.1.50", false)

	results := []Result{
		{
			IPAddress: ip,
			Status:    "up",
			Method:    "tcp",
		},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_ExistingHost_Updated(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.5")
	expectRecordUpdate(mock, "10.0.0.5", uuid.New(), false)

	results := []Result{
		{
			IPAddress: ip,
			Status:    "up",
			Method:    "ping",
		},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSaveDiscoveredHostsInNetwork_SharedMACSkipsMove verifies that when two
// IPs in the same sweep report the same MAC (proxy-ARP / multi-homed host),
// neither sighting triggers a MAC-based move lookup.
func TestSaveDiscoveredHostsInNetwork_SharedMACSkipsMove(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()
	const sharedMAC = "bc:24:11:aa:bb:cc"

	for _, ip := range []string{"192.168.1.10", "192.168.1.11"} {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
			WithArgs(ip).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
		// No findUniqueMovableHostByMAC query expected because macCounts[sharedMAC] == 2.
		mock.ExpectQuery(`INSERT INTO hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New()))
		mock.ExpectExec(`INSERT INTO host_ip_history`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO host_known_macs`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
	}

	results := []Result{
		{IPAddress: net.ParseIP("192.168.1.10"), Status: "up", Method: "arp", MACAddress: sharedMAC},
		{IPAddress: net.ParseIP("192.168.1.11"), Status: "up", Method: "arp", MACAddress: sharedMAC},
	}
	newIPs, saved, err := engine.saveDiscoveredHostsInNetwork(ctx, "192.168.1.0/24", results, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, len(results), saved)
	assert.Len(t, newIPs, 2)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSaveDiscoveredHostsInNetwork_ReconcilesDisplacedReplacement verifies that
// when a brand-new MAC appears at host A's old IP (.10) BEFORE host A is seen
// at its new IP (.50) in the same sweep, the replacement host at .10 is
// reconciled and inserted once A moves away instead of being lost.
func TestSaveDiscoveredHostsInNetwork_ReconcilesDisplacedReplacement(t *testing.T) {
	engine, mock := newEngine(t)
	results := expectDisplacedReplacement(mock, nil)
	newIPs, saved, err := engine.saveDiscoveredHostsInNetwork(t.Context(), "192.0.2.0/24", results, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, len(results), saved)
	// Only the replacement is new. The replay does not add a third sighting.
	require.Len(t, newIPs, 1)
	assert.Equal(t, results[0].IPAddress, newIPs[0])
	assert.NoError(t, mock.ExpectationsWereMet())
}

func expectDisplacedReplacement(mock sqlmock.Sqlmock, replayErr error) []Result {
	hostAID := uuid.New()
	hostBID := uuid.New()
	const (
		ipOld = "192.0.2.10"
		ipNew = "192.0.2.50"
		macA  = "00:00:5e:00:53:0a"
		macB  = "00:00:5e:00:53:0b"
	)
	results := []Result{
		{IPAddress: net.ParseIP(ipOld), Status: "up", Method: "arp", MACAddress: macB},
		{IPAddress: net.ParseIP(ipNew), Status: "up", Method: "arp", MACAddress: macA},
	}

	// 1. Sighting (ipOld, macB): occupied by host A (macA), macB unknown -> records conflict.
	mock.ExpectBegin()
	expectLookup := func() {
		mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ipOld).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(hostAID, macA, false))
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM host_known_macs`).WithArgs(hostAID, macB).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}))
	}
	expectLookup()
	mock.ExpectQuery("SELECT id FROM hosts WHERE id = ANY.*ORDER BY id FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(hostAID))
	expectLookup()
	expectCurrentSweep(mock)
	mock.ExpectExec(`INSERT INTO host_mac_conflicts`).WithArgs(hostAID, macB, "", db.MACSourceARP, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// 2. Sighting (ipNew, macA): free IP, macA matches host A -> moves A from ipOld to ipNew.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ipNew).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}).AddRow(hostAID, ipOld))
	expectCurrentSweep(mock)
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(hostAID, ipOld, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(hostAID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE hosts SET\s+ip_address = \$1::inet`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(hostAID, ipNew, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostAID, macA).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts WHERE host_id = \$1`).WithArgs(hostAID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// 3. Reconciliation replays (ipOld, macB) now that ipOld is free.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ipOld).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}))
	insert := mock.ExpectQuery(`INSERT INTO hosts`)
	if replayErr != nil {
		insert.WillReturnError(replayErr)
		mock.ExpectRollback()
		return results
	}
	insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(hostBID))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(hostBID, ipOld, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostBID, macB).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	return results
}

func TestSaveDiscoveredHosts_InsertError_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.10")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs("10.0.0.10").
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	mock.ExpectQuery(`INSERT INTO hosts`).
		WillReturnError(fmt.Errorf("unique constraint violation"))
	mock.ExpectRollback()

	results := []Result{{IPAddress: ip, Status: "up", Method: "tcp"}}

	err := engine.saveDiscoveredHosts(ctx, results)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_UpdateError_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.20")
	existingID := uuid.New()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs("10.0.0.20").
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(existingID, nil, false))
	mock.ExpectExec(`UPDATE hosts SET`).
		WillReturnError(fmt.Errorf("deadlock detected"))
	mock.ExpectRollback()

	results := []Result{{IPAddress: ip, Status: "down", Method: "arp"}}

	err := engine.saveDiscoveredHosts(ctx, results)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_SelectError_CollectsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.30")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs("10.0.0.30").
		WillReturnError(fmt.Errorf("table hosts does not exist"))
	mock.ExpectRollback()

	results := []Result{{IPAddress: ip, Status: "up", Method: "tcp"}}

	err := engine.saveDiscoveredHosts(ctx, results)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_MultipleHosts_PartialFailure(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip1 := net.ParseIP("10.1.0.1")
	ip2 := net.ParseIP("10.1.0.2")

	// First host: success (insert path).
	expectRecordInsert(mock, "10.1.0.1", false)

	// Second host: SELECT succeeds but UPDATE fails.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs("10.1.0.2").
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(uuid.New(), nil, false))
	mock.ExpectExec(`UPDATE hosts SET`).
		WillReturnError(fmt.Errorf("timeout"))
	mock.ExpectRollback()

	results := []Result{
		{IPAddress: ip1, Status: "up", Method: "tcp"},
		{IPAddress: ip2, Status: "up", Method: "tcp"},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	require.Error(t, err, "a partial failure should be surfaced")
	assert.Contains(t, err.Error(), "errors saving hosts")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_MultipleHosts_AllSucceed(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	hosts := []Result{
		{IPAddress: net.ParseIP("172.16.0.1"), Status: "up", Method: "ping"},
		{IPAddress: net.ParseIP("172.16.0.2"), Status: "up", Method: "ping"},
		{IPAddress: net.ParseIP("172.16.0.3"), Status: "down", Method: "ping"},
	}

	for _, h := range hosts {
		expectRecordInsert(mock, h.IPAddress.String(), false)
	}

	err := engine.saveDiscoveredHosts(ctx, hosts)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ─── Engine configuration helpers ────────────────────────────────────────────

func TestNewEngine_DefaultsApplied(t *testing.T) {
	e := NewEngine(nil)
	assert.Equal(t, defaultConcurrency, e.concurrency)
	assert.Equal(t, time.Duration(defaultTimeoutSeconds)*time.Second, e.timeout)
}

func TestSetConcurrency_UpdatesField(t *testing.T) {
	e := NewEngine(nil)
	e.SetConcurrency(25)
	assert.Equal(t, 25, e.concurrency)
}

func TestSetTimeout_UpdatesField(t *testing.T) {
	e := NewEngine(nil)
	e.SetTimeout(2 * time.Minute)
	assert.Equal(t, 2*time.Minute, e.timeout)
}

// ─── convertNmapResultsToDiscovery — RTT and vendor/MAC ───────────────────────

func TestConvertNmapResults_RTT_Populated(t *testing.T) {
	engine := &Engine{}

	// SRTT = "4000" means 4000 µs = 4 ms.
	nmapResult := &nmapexec.Report{Run: nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.1", AddrType: "ipv4"},
				},
				Status: nmap.Status{State: "up"},
				Times:  nmap.Times{SRTT: "4000"},
			},
		},
	}}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "ping")
	require.Len(t, results, 1)
	assert.Equal(t, 4*time.Millisecond, results[0].ResponseTime)
}

func TestConvertNmapResults_RTT_ZeroWhenMissing(t *testing.T) {
	engine := &Engine{}

	// Empty SRTT string → ResponseTime stays zero.
	nmapResult := &nmapexec.Report{Run: nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "10.0.0.1", AddrType: "ipv4"},
				},
				Status: nmap.Status{State: "up"},
				Times:  nmap.Times{SRTT: ""},
			},
		},
	}}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "ping")
	require.Len(t, results, 1)
	assert.Equal(t, time.Duration(0), results[0].ResponseTime)
}

func TestConvertNmapResults_VendorAndMAC_Populated(t *testing.T) {
	engine := &Engine{}

	nmapResult := &nmapexec.Report{Run: nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.2", AddrType: "ipv4"},
					{Addr: "aa:bb:cc:dd:ee:ff", AddrType: "mac", Vendor: "Cisco"},
				},
				Status: nmap.Status{State: "up"},
			},
		},
	}}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "arp")
	require.Len(t, results, 1)
	assert.Equal(t, "Cisco", results[0].Vendor)
	assert.Equal(t, "aa:bb:cc:dd:ee:ff", results[0].MACAddress)
}

func TestConvertNmapResults_MAC_NoVendor(t *testing.T) {
	engine := &Engine{}

	// MAC address present but Vendor is empty — MACAddress should be set, Vendor stays "".
	nmapResult := &nmapexec.Report{Run: nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.3", AddrType: "ipv4"},
					{Addr: "11:22:33:44:55:66", AddrType: "mac", Vendor: ""},
				},
				Status: nmap.Status{State: "up"},
			},
		},
	}}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "arp")
	require.Len(t, results, 1)
	assert.Equal(t, "11:22:33:44:55:66", results[0].MACAddress)
	assert.Equal(t, "", results[0].Vendor)
}

// ─── saveDiscoveredHosts — vendor / RTT / nil arg paths ───────────────────────

func TestSaveDiscoveredHosts_WithVendorAndRTT_Inserted(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.10.10.1")
	// bc:24:11:dd:ee:ff is globally administered (non-LAA), so MAC move lookup runs first.
	expectRecordInsert(mock, "10.10.10.1", true)

	results := []Result{
		{
			IPAddress:    ip,
			Status:       "up",
			Method:       "arp",
			Vendor:       "Apple",
			MACAddress:   "bc:24:11:dd:ee:ff",
			ResponseTime: 5 * time.Millisecond,
		},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_WithVendorAndRTT_Updated(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.10.10.2")
	expectRecordUpdate(mock, "10.10.10.2", uuid.New(), true)

	results := []Result{
		{
			IPAddress:    ip,
			Status:       "up",
			Method:       "arp",
			Vendor:       "Dell",
			ResponseTime: 10 * time.Millisecond,
		},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_EmptyVendorAndZeroRTT(t *testing.T) {
	// Vendor="" and ResponseTime=0 → $4/$5/$6 are nil (SQL NULL).
	// Both INSERT and UPDATE paths still succeed.
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip1 := net.ParseIP("10.10.10.3")
	ip2 := net.ParseIP("10.10.10.4")

	expectRecordInsert(mock, "10.10.10.3", false)
	expectRecordUpdate(mock, "10.10.10.4", uuid.New(), false)

	results := []Result{
		{IPAddress: ip1, Status: "up", Method: "ping"},
		{IPAddress: ip2, Status: "up", Method: "ping"},
	}

	err := engine.saveDiscoveredHosts(ctx, results)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// #1906: a response time below 1 ms is a measured one, not NULL, or a fast host
// would be averaged over its slow answers only.
func TestSaveDiscoveredHosts_ResponseTimeInMilliseconds(t *testing.T) {
	const ip = "192.0.2.41"
	for _, tt := range []struct {
		measured time.Duration
		want     any
	}{
		{0, nil},
		{time.Microsecond, 1},
		{400 * time.Microsecond, 1},
		{time.Millisecond, 1},
		{4900 * time.Microsecond, 4},
	} {
		t.Run(tt.measured.String(), func(t *testing.T) {
			engine, mock := newEngine(t)
			id := uuid.New()
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ip).
				WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(id, nil, false))
			mock.ExpectExec(`UPDATE hosts SET`).WithArgs(id, "up", "ping", nil, nil, tt.want, true, db.MACSourceARP).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO host_ip_history`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			require.NoError(t, engine.saveDiscoveredHosts(context.Background(), []Result{
				{IPAddress: net.ParseIP(ip), Status: "up", Method: "ping", ResponseTime: tt.measured},
			}))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// ─── dnsScan ──────────────────────────────────────────────────────────────────

func TestDnsScan_NilResolver_ReturnsError(t *testing.T) {
	// Engine created without WithDNSResolver → dnsScan must fail with a clear
	// error instead of panicking.
	engine := NewEngine(nil)
	ipnet := mustParseCIDR("192.168.1.0/30")

	results, err := engine.dnsScan(context.Background(), ipnet, 0, nil)

	require.Error(t, err)
	assert.Nil(t, results)
	assert.Contains(t, err.Error(), "no DNS resolver configured")
}

func TestDnsScan_WithResolver_ReturnsDiscoveredHosts(t *testing.T) {
	// Verify that WithDNSResolver wiring is correct: dnsScan delegates to
	// dnsSweep and returns its results unchanged.
	resolver, mock := newMockResolver(t,
		internaldns.WithLookupAddrFn(func(_ context.Context, ip string) ([]string, error) {
			return []string{ip + ".example.com"}, nil
		}),
	)
	// /30 has 2 usable host IPs — each triggers one cache-miss + upsert cycle.
	expectCacheMissAndUpsert(mock, true)
	expectCacheMissAndUpsert(mock, true)

	engine := NewEngine(nil).WithDNSResolver(resolver)
	ipnet := mustParseCIDR("192.168.1.0/30")

	results, err := engine.dnsScan(context.Background(), ipnet, 0, nil)

	require.NoError(t, err)
	require.Len(t, results, 2)
	for _, r := range results {
		assert.Equal(t, "up", r.Status)
		assert.Equal(t, "dns", r.Method)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ─── classifyDiscoveredHosts ──────────────────────────────────────────────────

func TestClassifyDiscoveredHosts_SkipsHostsWithoutVendor(t *testing.T) {
	engine, mock := newEngine(t)

	engine.classifyDiscoveredHosts(context.Background(), []Result{
		{IPAddress: net.ParseIP("192.168.1.50"), Status: "up"},
	})
	// No vendor, nothing new for the classifier: no DB calls.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestClassifyDiscoveredHosts_HostNotFound(t *testing.T) {
	engine, mock := newEngine(t)
	mock.ExpectQuery(`SELECT id, ip_address, .* FROM hosts WHERE ip_address = \$1 AND NOT ip_vacated`).
		WillReturnError(sql.ErrNoRows)

	engine.classifyDiscoveredHosts(context.Background(), []Result{
		{IPAddress: net.ParseIP("192.168.1.50"), Vendor: "Synology Incorporated"},
	})
	assert.NoError(t, mock.ExpectationsWereMet())
}

// containsArg matches a text argument that contains it.
type containsArg string

func (a containsArg) Match(v driver.Value) bool {
	s, ok := v.(string)
	return ok && strings.Contains(s, string(a))
}

func TestClassifyDiscoveredHosts_ClassifiesVendorHost(t *testing.T) {
	engine, mock := newEngine(t)
	id := uuid.New()

	mock.ExpectQuery(`SELECT id, ip_address, .* FROM hosts WHERE ip_address = \$1 AND NOT ip_vacated`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM hosts\s+WHERE id = ANY.* FOR NO KEY UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "source"}).AddRow(id, ""))
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "vendor", "os_family", "os_name", "os_confidence", "device_class", "open_and_closed_tcp",
			"os_source", "device_type", "device_type_source", "device_type_confidence", "device_type_evidence",
			"hostname", "mdns_name", "custom_name", "sys_descr", "sys_object_id", "sys_name", "period",
			"address", "mdns_at", "snmp_at", "os_at", "detected_name", "detected_family",
			"adapter_seen", "adapter_mac", "adapter_vendor", "has_os_report", "newer_fingerprint", "kubernetes_role",
			"mac", "is_vip", "ip_vacated", "hardware_override", "hardware_hostname", "smb",
		}).AddRow(id, "Synology Incorporated", "", "", 0, "", "", "", "", "", nil, nil, "", "", "", "", "", "", 0,
			"192.0.2.50", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false))
	mock.ExpectQuery(`FROM current_ports`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`FROM port_banners`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`SELECT host_id,host`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectExec(`UPDATE hosts`).
		WithArgs(containsArg(`"type":"nas"`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	engine.classifyDiscoveredHosts(context.Background(), []Result{
		{IPAddress: net.ParseIP("192.0.2.50"), Vendor: "Synology Incorporated"},
	})
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLocalSweepBoundary(t *testing.T) {
	var probe time.Time
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		probe = time.Now()
		return &nmapexec.Report{Run: nmap.Run{Hosts: []nmap.Host{{
			Addresses: []nmap.Address{{Addr: "192.0.2.1", AddrType: "ipv4"}}, Status: nmap.Status{State: "up"},
		}}}}, nil, nil
	})
	before := time.Now()
	found, err := NewEngine(nil).discoverHosts(t.Context(), uuid.New(),
		mustParseCIDR("192.0.2.0/30"), 2, &Config{Method: methodARP})
	require.NoError(t, err)
	require.Len(t, found.hosts, 1)
	assert.False(t, found.started.Before(before))
	assert.False(t, found.started.After(probe))
}

func expectCurrentSweep(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT EXISTS .*FROM hosts h JOIN address_periods").
		WillReturnRows(sqlmock.NewRows([]string{"newer"}).AddRow(false))
}
