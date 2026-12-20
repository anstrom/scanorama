// Package discovery provides network discovery functionality using nmap.
package discovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v3"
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

// stubBackgroundRun keeps the discovery that Discover starts in the
// background off the network: nmap is stubbed to fail, and the returned func
// waits until the run has saved the failed job, so it cannot outlive the
// test. Call it after expecting Discover's own insert.
func stubBackgroundRun(t *testing.T, mock sqlmock.Sqlmock) (wait func()) {
	t.Helper()
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return nil, nil, errors.New("stubbed nmap failure")
	})
	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			db.DiscoveryJobStatusFailed, sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg()).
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
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return nil, nil, fmt.Errorf("nmap failed")
	})
	database, mock := newMockDB(t)
	engine := NewEngine(database)

	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), nil, "192.168.1.0/30", "tcp", db.DiscoveryJobStatusRunning,
			sqlmock.AnyArg(), nil, 0, 0, nil, false).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), nil, "192.168.1.0/30", "tcp", db.DiscoveryJobStatusFailed,
			sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg()).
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

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: []Result{}}, uuid.Nil, "")
	assert.NoError(t, err)
	// No DB calls should have been made.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_NewHost_Inserted(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("192.168.1.50")

	// SELECT returns no rows → host does not exist yet → INSERT path.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("192.168.1.50").
		WillReturnRows(sqlmock.NewRows([]string{"id"})) // empty = not found

	mock.ExpectExec(`INSERT INTO hosts`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	results := []Result{
		{
			IPAddress: ip,
			Status:    "up",
			Method:    "tcp",
		},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_ExistingHost_Updated(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.5")
	existingID := uuid.New().String()

	// SELECT returns an existing row → UPDATE path.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.0.0.5").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(existingID))

	mock.ExpectExec(`UPDATE hosts`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	results := []Result{
		{
			IPAddress: ip,
			Status:    "up",
			Method:    "ping",
		},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_InsertError_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.10")

	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.0.0.10").
		WillReturnRows(sqlmock.NewRows([]string{"id"})) // not found

	mock.ExpectExec(`INSERT INTO hosts`).
		WillReturnError(fmt.Errorf("unique constraint violation"))

	results := []Result{{IPAddress: ip, Status: "up", Method: "tcp"}}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_UpdateError_ReturnsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.20")
	existingID := uuid.New().String()

	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.0.0.20").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(existingID))

	mock.ExpectExec(`UPDATE hosts`).
		WillReturnError(fmt.Errorf("deadlock detected"))

	results := []Result{{IPAddress: ip, Status: "down", Method: "arp"}}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_SelectError_CollectsError(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.0.0.30")

	// Returning a real (non-ErrNoRows) error from the SELECT.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.0.0.30").
		WillReturnError(fmt.Errorf("table hosts does not exist"))

	results := []Result{{IPAddress: ip, Status: "up", Method: "tcp"}}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "errors saving hosts")
}

func TestSaveDiscoveredHosts_MultipleHosts_PartialFailure(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip1 := net.ParseIP("10.1.0.1")
	ip2 := net.ParseIP("10.1.0.2")

	// First host: success (insert path).
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.1.0.1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(`INSERT INTO hosts`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	// Second host: SELECT succeeds but UPDATE fails.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.1.0.2").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))
	mock.ExpectExec(`UPDATE hosts`).
		WillReturnError(fmt.Errorf("timeout"))

	results := []Result{
		{IPAddress: ip1, Status: "up", Method: "tcp"},
		{IPAddress: ip2, Status: "up", Method: "tcp"},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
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
		mock.ExpectQuery(`SELECT id FROM hosts`).
			WithArgs(h.IPAddress.String()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(`INSERT INTO hosts`).
			WillReturnResult(sqlmock.NewResult(1, 1))
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: hosts}, uuid.Nil, "")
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
	nmapResult := &nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.1", AddrType: "ipv4"},
				},
				Status: nmap.Status{State: "up"},
				Times:  nmap.Times{SRTT: "4000"},
			},
		},
	}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "ping")
	require.Len(t, results, 1)
	assert.Equal(t, 4*time.Millisecond, results[0].ResponseTime)
}

func TestConvertNmapResults_RTT_ZeroWhenMissing(t *testing.T) {
	engine := &Engine{}

	// Empty SRTT string → ResponseTime stays zero.
	nmapResult := &nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "10.0.0.1", AddrType: "ipv4"},
				},
				Status: nmap.Status{State: "up"},
				Times:  nmap.Times{SRTT: ""},
			},
		},
	}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "ping")
	require.Len(t, results, 1)
	assert.Equal(t, time.Duration(0), results[0].ResponseTime)
}

func TestConvertNmapResults_VendorAndMAC_Populated(t *testing.T) {
	engine := &Engine{}

	nmapResult := &nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.2", AddrType: "ipv4"},
					{Addr: "aa:bb:cc:dd:ee:ff", AddrType: "mac", Vendor: "Cisco"},
				},
				Status: nmap.Status{State: "up"},
			},
		},
	}

	results := engine.convertNmapResultsToDiscovery(nmapResult, "arp")
	require.Len(t, results, 1)
	assert.Equal(t, "Cisco", results[0].Vendor)
	assert.Equal(t, "aa:bb:cc:dd:ee:ff", results[0].MACAddress)
}

func TestConvertNmapResults_MAC_NoVendor(t *testing.T) {
	engine := &Engine{}

	// MAC address present but Vendor is empty — MACAddress should be set, Vendor stays "".
	nmapResult := &nmap.Run{
		Hosts: []nmap.Host{
			{
				Addresses: []nmap.Address{
					{Addr: "192.168.1.3", AddrType: "ipv4"},
					{Addr: "11:22:33:44:55:66", AddrType: "mac", Vendor: ""},
				},
				Status: nmap.Status{State: "up"},
			},
		},
	}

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

	// SELECT returns no rows → INSERT path with non-nil $4/$5/$6.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.10.10.1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	mock.ExpectExec(`INSERT INTO hosts`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	results := []Result{
		{
			IPAddress:    ip,
			Status:       "up",
			Method:       "arp",
			Vendor:       "Apple",
			MACAddress:   "aa:bb:cc:dd:ee:ff",
			ResponseTime: 5 * time.Millisecond,
		},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveDiscoveredHosts_WithVendorAndRTT_Updated(t *testing.T) {
	engine, mock := newEngine(t)
	ctx := context.Background()

	ip := net.ParseIP("10.10.10.2")
	existingID := uuid.New().String()

	// SELECT returns existing ID → UPDATE path with non-nil $4/$6.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.10.10.2").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(existingID))

	mock.ExpectExec(`UPDATE hosts`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	results := []Result{
		{
			IPAddress:    ip,
			Status:       "up",
			Method:       "arp",
			Vendor:       "Dell",
			ResponseTime: 10 * time.Millisecond,
		},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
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
	existingID := uuid.New().String()

	// First host: no existing row → INSERT with all nil nullable args.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.10.10.3").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(`INSERT INTO hosts`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	// Second host: existing row → UPDATE with all nil nullable args.
	mock.ExpectQuery(`SELECT id FROM hosts`).
		WithArgs("10.10.10.4").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(existingID))
	mock.ExpectExec(`UPDATE hosts`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	results := []Result{
		// Vendor="", MACAddress="", ResponseTime=0 → all nullable args become nil.
		{IPAddress: ip1, Status: "up", Method: "ping"},
		{IPAddress: ip2, Status: "up", Method: "ping"},
	}

	err := engine.saveDiscoveredHosts(ctx, sweep{hosts: results}, uuid.Nil, "")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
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
	expectCacheMissAndUpsert(mock)
	expectCacheMissAndUpsert(mock)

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

func TestClassifyDiscovery(t *testing.T) {
	engine, mock := newEngine(t)
	id := uuid.New()
	const vendor = "Synology Incorporated"
	// Only the final call may consume the classifier expectations.
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN host_snmp_data`).WithArgs(id).WillReturnError(sql.ErrNoRows)
	engine.classifyDiscovery(t.Context(), db.DiscoveryInventoryResult{HostID: id}, "")
	engine.classifyDiscovery(t.Context(), db.DiscoveryInventoryResult{HostID: id, CandidateID: uuid.New()}, vendor)
	engine.classifyDiscovery(t.Context(), db.DiscoveryInventoryResult{HostID: id, Replay: true}, vendor)
	require.Error(t, mock.ExpectationsWereMet())
	engine.classifyDiscovery(t.Context(), db.DiscoveryInventoryResult{HostID: id}, vendor)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestClassifyDiscoveryVendor(t *testing.T) {
	engine, mock := newEngine(t)
	id := uuid.New()
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN host_snmp_data`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n"}).
			AddRow("Synology Incorporated", "", "", 0, "", "", "", "", "", "", "", "", "", ""))
	mock.ExpectQuery(`FROM port_scans`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"port", "protocol", "state", "category"}))
	mock.ExpectQuery(`FROM port_banners`).
		WillReturnRows(sqlmock.NewRows([]string{"text"}))
	mock.ExpectQuery(`http_title`).
		WillReturnRows(sqlmock.NewRows([]string{"http_title"}))
	mock.ExpectExec(`UPDATE hosts`).
		WithArgs(id, "nas", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	engine.classifyDiscovery(t.Context(), db.DiscoveryInventoryResult{HostID: id}, "Synology Incorporated")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryObservation(t *testing.T) {
	database, mock := newMockDB(t)
	engine := NewEngine(database)
	when := time.Now().UTC().Truncate(time.Second)
	runID := uuid.New()
	host := nmap.Host{
		Addresses: []nmap.Address{{Addr: "192.0.2.8", AddrType: "ipv4"}},
		Status:    nmap.Status{State: "up"},
		EndTime:   nmap.Timestamp(when),
	}
	convert := func() []Result {
		return engine.convertNmapResultsToDiscovery(&nmap.Run{Hosts: []nmap.Host{host}}, methodPing)
	}
	id := uuid.New()
	expectLocalRun(mock)
	mock.ExpectQuery("INSERT INTO hosts").WithArgs("192.0.2.8", "up", methodPing, nil, nil, nil).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	expectLocalHistory(mock)
	mock.ExpectExec("INSERT INTO host_observations").
		WithArgs(id, "192.0.2.8", nil, runID, "server", sqlmock.AnyArg(), "Scanorama server",
			when, "", true, nil, nil, "", "", "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, engine.saveDiscoveredHosts(context.Background(), sweep{hosts: convert()}, runID, ""))
	require.NoError(t, mock.ExpectationsWereMet())

	host.EndTime = nmap.Timestamp{}
	start := time.Now()
	assert.False(t, convert()[0].observedAt.Before(start))
	host.Status.Reason = "user-set"
	assert.True(t, convert()[0].observedAt.IsZero(), "assumed-up is not a sighting")
}

func TestLocalDiscoveryResponseSource(t *testing.T) {
	engine := &Engine{}
	ip := nmap.Address{Addr: "192.0.2.8", AddrType: "ipv4"}
	other := nmap.Address{Addr: "192.0.2.9", AddrType: "ipv4"}
	ip6 := nmap.Address{Addr: "2001:db8::8", AddrType: "ipv6"}
	mapped := nmap.Address{Addr: "::ffff:192.0.2.8", AddrType: "ipv6"}
	mac := nmap.Address{Addr: "00:11:22:33:44:55", AddrType: addrTypeMac, Vendor: "Example"}
	for _, tc := range []struct {
		name, method, reason string
		addresses            []nmap.Address
		want                 string
	}{
		{"ping received ARP", methodPing, "arp-response", []nmap.Address{ip, mac}, db.DiscoveryResponseARP},
		{"no MAC reported", methodPing, "arp-response", []nmap.Address{ip}, db.DiscoveryResponseARP},
		{"method only", "arp", "", []nmap.Address{ip, mac}, ""},
		{"different reply", "arp", "echo-reply", []nmap.Address{ip, mac}, ""},
		{"assumed up", "arp", "user-set", []nmap.Address{ip, mac}, ""},
		{"wrong family", methodPing, "arp-response", []nmap.Address{ip6, mac}, ""},
		{"IPv6 mapped", methodPing, "arp-response", []nmap.Address{mapped, mac}, ""},
		{"multiple MACs", methodPing, "arp-response", []nmap.Address{ip, mac, mac}, ""},
		{"multiple addresses", methodPing, "arp-response", []nmap.Address{ip, other, mac}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := nmap.Host{Addresses: tc.addresses, Status: nmap.Status{State: "up", Reason: tc.reason}}
			results := engine.convertNmapResultsToDiscovery(&nmap.Run{Hosts: []nmap.Host{host}}, tc.method)
			require.Len(t, results, 1)
			assert.Equal(t, tc.want, results[0].response)
			assert.Equal(t, tc.method, results[0].Method)
		})
	}
}

func TestSaveDiscoveryResponse(t *testing.T) {
	engine, mock := newEngine(t)
	when := time.Now().UTC().Truncate(time.Second)
	runID, id := uuid.New(), uuid.New()
	host := nmap.Host{
		Addresses: []nmap.Address{{Addr: "192.0.2.8", AddrType: "ipv4"}},
		Status:    nmap.Status{State: "up", Reason: "arp-response"},
		EndTime:   nmap.Timestamp(when),
	}
	results := engine.convertNmapResultsToDiscovery(&nmap.Run{Hosts: []nmap.Host{host}}, methodPing)
	expectLocalRun(mock)
	mock.ExpectQuery("INSERT INTO hosts").WithArgs("192.0.2.8", "up", methodPing, nil, nil, nil).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	expectLocalHistory(mock)
	mock.ExpectExec("INSERT INTO host_observations").
		WithArgs(id, "192.0.2.8", nil, runID, "server", sqlmock.AnyArg(), "Scanorama server",
			when, "", true, nil, nil, "", "", "arp-response").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, engine.saveDiscoveredHosts(t.Context(), sweep{hosts: results}, runID, ""))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCompleteForDeviceMatching(t *testing.T) {
	e := &Engine{}
	ip := nmap.Address{Addr: "192.0.2.8", AddrType: "ipv4"}
	mac := nmap.Address{Addr: "00:11:22:33:44:55", AddrType: addrTypeMac, Vendor: "Example"}
	host := nmap.Host{Status: nmap.Status{State: "up", Reason: "arp-response"}, Addresses: []nmap.Address{ip, mac}}
	second := host
	second.Addresses = []nmap.Address{{Addr: "192.0.2.9", AddrType: "ipv4"}, mac, mac}
	results := e.convertNmapResultsToDiscovery(&nmap.Run{Hosts: []nmap.Host{host, second}}, methodPing)
	require.Len(t, results, 2)
	assert.True(t, sweep{hosts: results[:1]}.completeForMatching())
	assert.False(t, sweep{hosts: results}.completeForMatching())
	assert.False(t, sweep{hosts: results[:1], truncated: true}.completeForMatching())
	assert.False(t, sweep{hosts: results[:1], unprivileged: true}.completeForMatching())
	results[0].Error = "incomplete result"
	assert.False(t, sweep{hosts: results[:1]}.completeForMatching())
}

// A complete batch can look up a prior claim. With a truncated batch the
// same report still becomes a sighting, without attempting a device link.
func TestSaveDeviceMove(t *testing.T) {
	const cidr = "192.0.2.0/24"
	const mac = "00:11:22:33:44:55"
	for _, tc := range []struct {
		name            string
		truncated, fail bool
	}{
		{"complete", false, false},
		{"partial", true, false},
		{"claim lookup failed", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, mock := newEngine(t)
			when := time.Now().UTC().Truncate(time.Second)
			run, network, host := uuid.New(), uuid.New(), uuid.New()
			hit := Result{IPAddress: net.ParseIP("192.0.2.75"), MACAddress: mac, Method: methodPing,
				Status: db.HostStatusUp, response: db.DiscoveryResponseARP, observedAt: when}
			mock.ExpectBegin()
			mock.ExpectExec("SELECT id FROM networks").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT network_id,network::text").WillReturnRows(
				sqlmock.NewRows([]string{"id", "network", "method", "start", "stopped", "matches"}).
					AddRow(network, cidr, methodPing, when, false, true))
			mock.ExpectQuery("SELECT host_id,outcome,candidate_id,report_digest").WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery("INSERT INTO hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(host))
			expectLocalHistory(mock)
			if !tc.truncated {
				claim := mock.ExpectQuery("SELECT h.id,host.*pg_try_advisory_xact_lock").WithArgs(mac)
				if tc.fail {
					claim.WillReturnError(errors.New("lookup failed"))
				} else {
					claim.WillReturnError(sql.ErrNoRows)
				}
			}
			if tc.fail {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("INSERT INTO host_observations").WithArgs(host, hit.IPAddress.String(), nil, run,
					"server", sqlmock.AnyArg(), "Scanorama server", when, mac, true, nil, network, cidr, methodPing,
					db.DiscoveryResponseARP).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO discovery_inventory_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			found := sweep{hosts: []Result{hit}, truncated: tc.truncated}
			err := engine.saveDiscoveredHosts(t.Context(), found, run, cidr)
			if tc.fail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
