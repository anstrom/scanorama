//go:build integration

package db

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// ── Scan repository ───────────────────────────────────────────────────────────

func TestScanRepository_CreateAndGet(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	source := ScanSourceAPI
	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-create",
		Targets:  []string{"127.0.0.1"},
		ScanType: "connect",
		Ports:    "22,80",
		Source:   &source,
	})
	require.NoError(t, err)
	require.NotNil(t, scan)
	assert.NotEqual(t, uuid.Nil, scan.ID)
	assert.Equal(t, "test-scan-create", scan.Name)
	assert.Equal(t, "connect", scan.ScanType)
	assert.Equal(t, "22,80", scan.Ports)

	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	got, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, scan.ID, got.ID)
	assert.Equal(t, scan.Name, got.Name)
	assert.Equal(t, "pending", got.Status)
	// PortsScanned should be populated from the ports field.
	require.NotNil(t, got.PortsScanned)
	assert.Equal(t, "22,80", *got.PortsScanned)
	// ErrorMessage should be nil for a freshly created scan.
	assert.Nil(t, got.ErrorMessage)
	// DurationStr should be nil until both timestamps are set.
	assert.Nil(t, got.DurationStr)
	// The detail carries the same origin and result summary as the list (#1406).
	require.NotNil(t, got.Source)
	assert.Equal(t, ScanSourceAPI, *got.Source)
	require.NotNil(t, got.OpenPorts)
	assert.Zero(t, *got.OpenPorts)
	assert.Nil(t, got.HostsUp, "a scan that has not run reports no host count")
}

func TestScanRepository_GetScan_NotFound(t *testing.T) {
	db := connectTestDB(t)

	_, err := NewScanRepository(db).GetScan(context.Background(), uuid.New())
	require.Error(t, err)
}

func TestScanRepository_ListScans(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-list",
		Targets:  []string{"127.0.0.2"},
		ScanType: "connect",
		Ports:    "443",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	scans, total, err := NewScanRepository(db).ListScans(ctx, ScanFilters{}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	assert.GreaterOrEqual(t, len(scans), 1)

	// Find our scan in the list and check the new derived fields.
	var found *Scan
	for _, s := range scans {
		if s.ID == scan.ID {
			found = s
			break
		}
	}
	require.NotNil(t, found, "created scan should appear in ListScans")
	require.NotNil(t, found.PortsScanned)
	assert.Equal(t, "443", *found.PortsScanned)
	assert.Nil(t, found.ErrorMessage)
}

func TestScanRepository_UpdateScan(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-update",
		Targets:  []string{"127.0.0.1"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	ports := "22,443"
	updated, err := NewScanRepository(db).UpdateScan(ctx, scan.ID, UpdateScanInput{Ports: &ports})
	require.NoError(t, err)
	assert.Equal(t, "22,443", updated.Ports)
}

func TestScanRepository_UpdateScan_NotFound(t *testing.T) {
	db := connectTestDB(t)

	ports := "80"
	_, err := NewScanRepository(db).UpdateScan(context.Background(), uuid.New(), UpdateScanInput{Ports: &ports})
	require.Error(t, err)
}

func TestScanRepository_DeleteScan(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-delete",
		Targets:  []string{"127.0.0.3"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)

	require.NoError(t, NewScanRepository(db).DeleteScan(ctx, scan.ID))

	_, err = NewScanRepository(db).GetScan(ctx, scan.ID)
	require.Error(t, err)
}

func TestScanRepository_DeleteScan_NotFound(t *testing.T) {
	db := connectTestDB(t)

	err := NewScanRepository(db).DeleteScan(context.Background(), uuid.New())
	require.Error(t, err)
}

func TestScanRepository_DeleteScan_Running(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-running",
		Targets:  []string{"127.0.0.5"},
		ScanType: "connect",
		Ports:    "80",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	require.NoError(t, NewScanRepository(db).StartScan(ctx, scan.ID))
	t.Cleanup(func() { _ = NewScanRepository(db).StopScan(ctx, scan.ID) })

	// Deleting a running scan should return a conflict error.
	err = NewScanRepository(db).DeleteScan(ctx, scan.ID)
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err), "expected conflict error, got: %v", err)
}

func TestScanRepository_StartCompleteScan(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-lifecycle",
		Targets:  []string{"127.0.0.4"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	require.NoError(t, NewScanRepository(db).StartScan(ctx, scan.ID))

	started, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", started.Status)
	assert.NotNil(t, started.StartedAt)

	require.NoError(t, NewScanRepository(db).CompleteScan(ctx, scan.ID))

	completed, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "completed", completed.Status)
	assert.NotNil(t, completed.CompletedAt)
	// DurationStr should now be populated since both timestamps are set.
	assert.NotNil(t, completed.DurationStr)
}

func TestScanRepository_CompleteScanStampsNetworkLastScan(t *testing.T) {
	db := newHostScratchDB(t)
	ctx := context.Background()

	var networkID uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx, `
		INSERT INTO networks (name, cidr, discovery_method)
		VALUES ('last-scan-test', '127.0.9.0/24', 'tcp') RETURNING id`).Scan(&networkID))

	netRepo := NewNetworkRepository(db)
	lastScan := func() *time.Time {
		n, err := netRepo.GetNetwork(ctx, networkID)
		require.NoError(t, err)
		return n.LastScan
	}
	newJob := func(targets string, source ...string) uuid.UUID {
		var src *string
		if len(source) > 0 {
			src = &source[0]
		}
		var id uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx, `
			INSERT INTO scan_jobs (network_id, status, started_at, execution_details, source)
			VALUES ($1, 'running', NOW(), jsonb_build_object('scan_targets', $2::jsonb), $3) RETURNING id`,
			networkID, targets, src).Scan(&id))
		return id
	}

	n, err := netRepo.GetNetwork(ctx, networkID)
	require.NoError(t, err)
	assert.Nil(t, n.LastScan)
	assert.Equal(t, 3600, n.ScanIntervalSeconds)
	assert.Equal(t, "connect", n.ScanType)
	assert.Equal(t, "22,80,443,8080", n.ScanPorts)

	repo := NewScanRepository(db)

	// A scan of one host inside the network does not count as a scan of it.
	require.NoError(t, repo.CompleteScan(ctx, newJob(`["127.0.9.5"]`)))
	assert.Nil(t, lastScan())

	// A scan of the network's CIDR does.
	require.NoError(t, repo.CompleteScan(ctx, newJob(`["127.0.9.0/24"]`)))
	assert.NotNil(t, lastScan())

	// So does one host scan of a scheduled scan of the network.
	_, err = db.ExecContext(ctx, "UPDATE networks SET last_scan = NULL WHERE id = $1", networkID)
	require.NoError(t, err)
	require.NoError(t, repo.CompleteScan(ctx, newJob(`["127.0.9.5"]`, ScanSourceScheduled)))
	assert.NotNil(t, lastScan())

	// A scan another machine ran ended before its report was stored: the scan
	// is completed then, and a network scanned since keeps the later time.
	since := *lastScan()
	started := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	ended := started.Add(10 * time.Minute)
	remoteJob := func() uuid.UUID {
		id := newJob(`["127.0.9.0/24"]`, ScanSourceRemote)
		_, err := db.ExecContext(ctx, "UPDATE scan_jobs SET started_at = $2 WHERE id = $1", id, started)
		require.NoError(t, err)
		return id
	}
	completedAt := func(id uuid.UUID) (at time.Time) {
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT completed_at FROM scan_jobs WHERE id = $1 AND status = 'completed'", id).Scan(&at))
		return at
	}
	late := remoteJob()
	require.NoError(t, repo.CompleteScanAt(ctx, late, ended))
	assert.True(t, completedAt(late).Equal(ended), "completed when the scan ended, got %s", completedAt(late))
	assert.True(t, lastScan().Equal(since), "the network was scanned since, got %s", lastScan())

	_, err = db.ExecContext(ctx, "UPDATE networks SET last_scan = NULL WHERE id = $1", networkID)
	require.NoError(t, err)
	require.NoError(t, repo.CompleteScanAt(ctx, remoteJob(), ended))
	require.NotNil(t, lastScan())
	assert.True(t, lastScan().Equal(ended), "last scanned when the scan ended, got %s", lastScan())

	// An end the scanner's clock puts in the future, or before the start, is brought within.
	ahead, before := remoteJob(), remoteJob()
	require.NoError(t, repo.CompleteScanAt(ctx, ahead, time.Now().Add(time.Hour)))
	assert.False(t, completedAt(ahead).After(time.Now().Add(time.Minute)), "got %s", completedAt(ahead))
	require.NoError(t, repo.CompleteScanAt(ctx, before, started.Add(-time.Hour)))
	assert.True(t, completedAt(before).Equal(started), "got %s", completedAt(before))
}

func TestScanJobRepository_StampNetworkLastScan(t *testing.T) {
	db := newHostScratchDB(t)
	ctx := context.Background()

	var networkID uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx, `
		INSERT INTO networks (name, cidr, discovery_method)
		VALUES ('stamp-test', '127.0.8.0/24', 'tcp') RETURNING id`).Scan(&networkID))

	netRepo := NewNetworkRepository(db)
	repo := NewScanJobRepository(db)
	newJob := func(targets, source string) uuid.UUID {
		var id uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx, `
			INSERT INTO scan_jobs (network_id, status, started_at, completed_at, execution_details, source)
			VALUES ($1, 'completed', NOW(), NOW(), jsonb_build_object('scan_targets', $2::jsonb), $3)
			RETURNING id`,
			networkID, targets, source).Scan(&id))
		return id
	}

	require.NoError(t, repo.StampNetworkLastScan(ctx, newJob(`["127.0.8.7"]`, ScanSourceAPI)))
	n, err := netRepo.GetNetwork(ctx, networkID)
	require.NoError(t, err)
	assert.Nil(t, n.LastScan, "an ad-hoc single host scan leaves last_scan alone")

	require.NoError(t, repo.StampNetworkLastScan(ctx, newJob(`["127.0.8.0/24"]`, ScanSourceAPI)))
	n, err = netRepo.GetNetwork(ctx, networkID)
	require.NoError(t, err)
	assert.NotNil(t, n.LastScan)

	// A host scan of a scheduled scan of the network is part of scanning it.
	_, err = db.ExecContext(ctx, "UPDATE networks SET last_scan = NULL WHERE id = $1", networkID)
	require.NoError(t, err)
	require.NoError(t, repo.StampNetworkLastScan(ctx, newJob(`["127.0.8.7"]`, ScanSourceScheduled)))
	n, err = netRepo.GetNetwork(ctx, networkID)
	require.NoError(t, err)
	assert.NotNil(t, n.LastScan, "a scheduled host scan of the network stamps last_scan")
}

func TestScanRepository_StopScan(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-stop",
		Targets:  []string{"127.0.0.1"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	require.NoError(t, NewScanRepository(db).StartScan(ctx, scan.ID))
	require.NoError(t, NewScanRepository(db).StopScan(ctx, scan.ID))

	stopped, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "failed", stopped.Status)
	require.NotNil(t, stopped.ErrorMessage, "a stopped scan records why it ended")
	assert.Equal(t, scanStoppedMessage, *stopped.ErrorMessage)

	// The runner finishing after the stop must not flip the scan to completed.
	err = NewScanRepository(db).CompleteScan(ctx, scan.ID)
	assert.True(t, errors.IsConflict(err), "completing a stopped scan should conflict, got: %v", err)
	after, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "failed", after.Status)
}

// TestScanRepository_QueueLifecycle exercises the waiting state against the
// real schema: a queued scan stays pending, is listed for dispatch, and can be
// cancelled without violating check_status_timing.
func TestScanRepository_QueueLifecycle(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	repo := NewScanRepository(db)

	newScan := func(name string) *Scan {
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name:     name,
			Targets:  []string{"127.0.0.6"},
			ScanType: "connect",
			Ports:    "22",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })
		return scan
	}

	t.Run("queued scan stays pending and is listed", func(t *testing.T) {
		scan := newScan("test-scan-queue-list")
		require.NoError(t, repo.QueueScan(ctx, scan.ID))

		got, err := repo.GetScan(ctx, scan.ID)
		require.NoError(t, err)
		assert.Equal(t, ScanJobStatusPending, got.Status)

		err = repo.QueueScan(ctx, scan.ID)
		assert.True(t, errors.IsConflict(err), "second queue should conflict, got: %v", err)

		ids, err := repo.ListQueuedScanIDs(ctx, 1000)
		require.NoError(t, err)
		assert.Contains(t, ids, scan.ID)
		count, err := repo.CountQueuedScans(ctx)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, count, 1)

		require.NoError(t, repo.StartScan(ctx, scan.ID))
		ids, err = repo.ListQueuedScanIDs(ctx, 1000)
		require.NoError(t, err)
		assert.NotContains(t, ids, scan.ID, "running scans are not waiting")
		require.NoError(t, repo.CompleteScan(ctx, scan.ID))
	})

	t.Run("stopping a queued scan cancels it", func(t *testing.T) {
		scan := newScan("test-scan-queue-cancel")
		require.NoError(t, repo.QueueScan(ctx, scan.ID))
		require.NoError(t, repo.StopScan(ctx, scan.ID))

		got, err := repo.GetScan(ctx, scan.ID)
		require.NoError(t, err)
		assert.Equal(t, "failed", got.Status)
		require.NotNil(t, got.ErrorMessage)
		assert.Equal(t, scanCancelledMessage, *got.ErrorMessage)

		err = repo.StartScan(ctx, scan.ID)
		assert.True(t, errors.IsConflict(err), "a cancelled scan must not start, got: %v", err)
	})

	t.Run("stopping a scan that was never queued conflicts", func(t *testing.T) {
		scan := newScan("test-scan-queue-unqueued")
		err := repo.StopScan(ctx, scan.ID)
		assert.True(t, errors.IsConflict(err), "got: %v", err)
	})
}

// TestScanRepository_FailUnqueuedScans runs the #1309 sweep against the real
// schema: an old scan that was never queued is failed (satisfying
// check_status_timing), while a newer one and a queued one stay pending.
func TestScanRepository_FailUnqueuedScans(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	newScan := func(name string, age time.Duration) *Scan {
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: []string{"127.0.0.7"}, ScanType: "connect", Ports: "22",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })
		_, err = db.ExecContext(ctx, `UPDATE scan_jobs SET created_at = NOW() - $2::interval WHERE id = $1`,
			scan.ID, fmt.Sprintf("%d seconds", int(age.Seconds())))
		require.NoError(t, err)
		return scan
	}
	orphan := newScan("test-scan-unqueued-orphan", 48*time.Hour)
	fresh := newScan("test-scan-unqueued-fresh", time.Minute)
	queued := newScan("test-scan-unqueued-queued", 48*time.Hour)
	require.NoError(t, repo.QueueScan(ctx, queued.ID))

	n, err := repo.FailUnqueuedScans(ctx, time.Now().Add(-24*time.Hour))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, int64(1))

	got, err := repo.GetScan(ctx, orphan.ID)
	require.NoError(t, err)
	assert.Equal(t, ScanJobStatusFailed, got.Status)
	require.NotNil(t, got.ErrorMessage)
	assert.Equal(t, UnqueuedScanMessage, *got.ErrorMessage)
	for _, id := range []uuid.UUID{fresh.ID, queued.ID} {
		got, err := repo.GetScan(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, ScanJobStatusPending, got.Status)
	}
}

func TestScanRepository_GetScanResults(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-results",
		Targets:  []string{"127.0.0.1"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	// No results yet — should return empty slice, not error.
	results, total, err := NewScanRepository(db).GetScanResults(ctx, scan.ID, 0, 10, "")
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, results)
}

func TestScanRepository_GetScanSummary(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-summary",
		Targets:  []string{"127.0.0.1"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	summary, err := NewScanRepository(db).GetScanSummary(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, scan.ID, summary.ScanID)
	assert.Equal(t, 0, summary.TotalPorts)
	assert.Equal(t, int64(0), summary.Duration, "a scan that has not run has no duration")

	// A 57 ms scan with no port results: the duration is in milliseconds.
	_, err = db.ExecContext(ctx, `UPDATE scan_jobs
		SET status = 'completed',
		    started_at = TIMESTAMPTZ '2026-01-01 00:00:00+00',
		    completed_at = TIMESTAMPTZ '2026-01-01 00:00:00.057+00'
		WHERE id = $1`, scan.ID)
	require.NoError(t, err)

	summary, err = NewScanRepository(db).GetScanSummary(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(57), summary.Duration)
	assert.Equal(t, 0, summary.TotalHosts)
}

// ── ScanJob repository ────────────────────────────────────────────────────────

func TestScanJobRepository_CreateAndGet(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE name = 'job-repo-target'")
	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE cidr = '10.0.0.1/32'")
	networkID := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES (
			$1, $2, $3,
			'tcp', true, false, 0, '22', 'connect'
		)`,
		networkID, "job-repo-target", "10.0.0.1/32")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", networkID)
	})

	jobRepo := NewScanJobRepository(db)
	jobID := uuid.New()
	job := &ScanJob{ID: jobID, NetworkID: &networkID, Status: ScanJobStatusPending}
	require.NoError(t, jobRepo.Create(ctx, job))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id = $1", jobID)
	})

	got, err := jobRepo.GetByID(ctx, jobID)
	require.NoError(t, err)
	assert.Equal(t, jobID, got.ID)
	assert.Equal(t, ScanJobStatusPending, got.Status)
}

// TestScanJobRepository_CreateAtStartTime: a job stored once it has run, as a
// scheduled host scan is, is created at its start time rather than after it
// completed; a job with no start time is created now.
func TestScanJobRepository_CreateAtStartTime(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	jobRepo := NewScanJobRepository(db)

	started := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	completed := started.Add(30 * time.Second)
	ran := &ScanJob{
		ID: uuid.New(), Status: ScanJobStatusCompleted, StartedAt: &started, CompletedAt: &completed,
	}
	require.NoError(t, jobRepo.Create(ctx, ran))
	pending := &ScanJob{ID: uuid.New(), Status: ScanJobStatusPending}
	before := time.Now()
	require.NoError(t, jobRepo.Create(ctx, pending))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id IN ($1, $2)", ran.ID, pending.ID)
	})

	assert.True(t, ran.CreatedAt.Equal(started), "created_at %v, want started_at %v", ran.CreatedAt, started)
	got, err := jobRepo.GetByID(ctx, ran.ID)
	require.NoError(t, err)
	assert.False(t, got.CreatedAt.After(*got.StartedAt), "created_at must not be later than started_at")

	assert.WithinDuration(t, before, pending.CreatedAt, time.Minute)
}

// TestScanJobRepository_RecordFailed: the record of a failed scan is written in
// one statement, whether or not the job's row exists already, and never
// replaces a final status.
func TestScanJobRepository_RecordFailed(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	jobRepo := NewScanJobRepository(db)
	started := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	completed := started.Add(30 * time.Second)
	message := "nmap failed"

	cases := map[string]struct {
		existing string // status of the row stored before, if any
		want     string
	}{
		"no row":        {"", ScanJobStatusFailed},
		"running row":   {ScanJobStatusRunning, ScanJobStatusFailed},
		"completed row": {ScanJobStatusCompleted, ScanJobStatusCompleted},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			job := &ScanJob{ID: uuid.New(), StartedAt: &started}
			t.Cleanup(func() {
				_, _ = db.ExecContext(context.Background(), "DELETE FROM scan_jobs WHERE id = $1", job.ID)
			})
			if tc.existing != "" {
				job.Status = tc.existing
				job.ScanStats = JSONB(`{"hosts_up": 1}`)
				require.NoError(t, jobRepo.Create(ctx, job))
			}
			job.ScanStats = nil
			job.CompletedAt = &completed
			job.ErrorMessage = &message

			require.NoError(t, jobRepo.RecordFailed(ctx, job))

			got, err := jobRepo.GetByID(ctx, job.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Status)
			assert.True(t, got.StartedAt.Equal(started))
			assert.True(t, got.CreatedAt.Equal(started), "created when it started, as by Create")
			if tc.existing != "" {
				assert.JSONEq(t, `{"hosts_up": 1}`, got.ScanStats.String(), "the row keeps its stats")
			}
			if tc.want != ScanJobStatusFailed {
				assert.Nil(t, got.ErrorMessage)
				return
			}
			require.NotNil(t, got.CompletedAt)
			assert.True(t, got.CompletedAt.Equal(completed))
			require.NotNil(t, got.ErrorMessage)
			assert.Equal(t, message, *got.ErrorMessage)
		})
	}
}

func TestScanJobRepository_UpdateStatus(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE name = 'job-status-target'")
	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE cidr = '10.0.0.2/32'")
	networkID := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES (
			$1, $2, $3,
			'tcp', true, false, 0, '22', 'connect'
		)`,
		networkID, "job-status-target", "10.0.0.2/32")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", networkID)
	})

	jobRepo := NewScanJobRepository(db)
	jobID := uuid.New()
	require.NoError(t, jobRepo.Create(ctx, &ScanJob{
		ID: jobID, NetworkID: &networkID, Status: ScanJobStatusPending,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id = $1", jobID)
	})

	require.NoError(t, jobRepo.UpdateStatus(ctx, jobID, ScanJobStatusRunning, nil))

	got, err := jobRepo.GetByID(ctx, jobID)
	require.NoError(t, err)
	assert.Equal(t, ScanJobStatusRunning, got.Status)
}

// ── PortScan repository ───────────────────────────────────────────────────────

func TestPortScanRepository_CreateBatchAndGetByHost(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	// Insert a host to attach port scans to.
	hostRepo := NewHostRepository(db)
	hostID := uuid.New()
	ip := IPAddr{IP: net.ParseIP("10.0.1.1")}
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "10.0.1.1")
	require.NoError(t, hostRepo.CreateOrUpdate(ctx, &Host{
		ID:        hostID,
		IPAddress: ip,
		Status:    HostStatusUp,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "10.0.1.1")
	})

	// Insert a network and scan job to attach port scans to.
	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE name = 'port-scan-batch-target'")
	_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE cidr = '10.0.1.1/32'")
	networkID := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES (
			$1, $2, $3,
			'tcp', true, false, 0, '22,80', 'connect'
		)`,
		networkID, "port-scan-batch-target", "10.0.1.1/32")
	require.NoError(t, err)
	jobRepo := NewScanJobRepository(db)
	jobID := uuid.New()
	require.NoError(t, jobRepo.Create(ctx, &ScanJob{
		ID: jobID, NetworkID: &networkID, Status: ScanJobStatusPending,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id = $1", jobID)
		_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", networkID)
	})

	portRepo := NewPortScanRepository(db)
	batch := []*PortScan{
		{ID: uuid.New(), JobID: jobID, HostID: hostID, Port: 22, Protocol: "tcp", State: "open"},
		{ID: uuid.New(), JobID: jobID, HostID: hostID, Port: 80, Protocol: "tcp", State: "open"},
	}
	held, err := portRepo.CreateBatch(ctx, hostID, ip.String(), EvidenceRead{}, batch)
	require.NoError(t, err)
	require.True(t, held)

	got, err := portRepo.GetByHost(ctx, hostID)
	require.NoError(t, err)
	assert.Len(t, got, 2)
}

// ── Network repository (raw SQL) ──────────────────────────────────────────────

func TestNetworkRepository_CRUD(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	id := uuid.New()

	// 1. Insert
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES (
			$1, $2, $3,
			'tcp', true, true, 3600, '22', 'connect'
		)`,
		id, "crud-network", "192.168.99.0/24")
	require.NoError(t, err)

	// 2. Select back
	var got Network
	err = db.GetContext(ctx, &got,
		`SELECT id, name, cidr, is_active, scan_enabled, scan_interval_seconds,
		        scan_ports, scan_type, discovery_method, host_count, active_host_count,
		        created_at, updated_at
		 FROM networks WHERE id = $1`,
		id)
	require.NoError(t, err)

	// 3. Verify
	assert.Equal(t, id, got.ID)
	assert.Equal(t, "crud-network", got.Name)
	assert.True(t, got.IsActive)
	assert.True(t, got.ScanEnabled)
	assert.Equal(t, 3600, got.ScanIntervalSeconds)
	assert.Equal(t, "22", got.ScanPorts)
	assert.Equal(t, "connect", got.ScanType)
	assert.Equal(t, "tcp", got.DiscoveryMethod)

	// 4. Delete
	_, err = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", id)
	require.NoError(t, err)

	// Confirm deletion
	err = db.GetContext(ctx, &got, "SELECT id FROM networks WHERE id = $1", id)
	require.Error(t, err)
}

// ── Profile repository ────────────────────────────────────────────────────────

func TestProfileRepository_CRUD(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	profileRepo := NewProfileRepository(db)

	// Create.
	profile, err := profileRepo.CreateProfile(ctx, CreateProfileInput{
		Name:     "test-profile-crud",
		ScanType: "connect",
		Ports:    "22,80,443",
	})
	require.NoError(t, err)
	require.NotNil(t, profile)
	assert.Equal(t, "test-profile-crud", profile.Name)
	t.Cleanup(func() { _ = profileRepo.DeleteProfile(ctx, profile.ID) })

	// Get.
	got, err := profileRepo.GetProfile(ctx, profile.ID)
	require.NoError(t, err)
	assert.Equal(t, profile.ID, got.ID)
	assert.Equal(t, "connect", got.ScanType)
	assert.Equal(t, "22,80,443", got.Ports)

	// List.
	profiles, total, err := profileRepo.ListProfiles(ctx, ProfileFilters{}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	var found bool
	for _, p := range profiles {
		if p.ID == profile.ID {
			found = true
			break
		}
	}
	assert.True(t, found, "created profile should appear in ListProfiles")

	// List with filter.
	filtered, _, err := profileRepo.ListProfiles(ctx, ProfileFilters{ScanType: "connect"}, 0, 100)
	require.NoError(t, err)
	for _, p := range filtered {
		assert.Equal(t, "connect", p.ScanType)
	}

	// Search by part of the name, ignoring case; an underscore is not a wildcard.
	matches, matched, err := profileRepo.ListProfiles(ctx, ProfileFilters{Search: "PROFILE-crud"}, 0, 100)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, int64(1), matched)
	assert.Equal(t, profile.ID, matches[0].ID)
	none, _, err := profileRepo.ListProfiles(ctx, ProfileFilters{Search: "profile_crud"}, 0, 100)
	require.NoError(t, err)
	assert.Empty(t, none)

	// Update.
	ports := "22,443"
	updated, err := profileRepo.UpdateProfile(ctx, profile.ID, UpdateProfileInput{Ports: &ports})
	require.NoError(t, err)
	assert.Equal(t, "22,443", updated.Ports)

	// Delete.
	require.NoError(t, profileRepo.DeleteProfile(ctx, profile.ID))
	_, err = profileRepo.GetProfile(ctx, profile.ID)
	require.Error(t, err)
}

func TestProfileRepository_CreateProfile_DuplicateName(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	profileRepo := NewProfileRepository(db)

	// A unique name, so a profile an interrupted run left behind can't cause
	// the conflict on the first insert.
	name := "test-duplicate-profile-" + uuid.NewString()
	profile, err := profileRepo.CreateProfile(ctx, CreateProfileInput{
		Name:     name,
		ScanType: "connect",
		Ports:    "80,443",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = profileRepo.DeleteProfile(ctx, profile.ID) })

	// Creating a second profile with the same name should return a conflict error.
	_, err = profileRepo.CreateProfile(ctx, CreateProfileInput{
		Name:     name,
		ScanType: "connect",
		Ports:    "22",
	})
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err), "expected conflict error, got: %v", err)
}

func TestProfileRepository_GetProfile_NotFound(t *testing.T) {
	db := connectTestDB(t)

	_, err := NewProfileRepository(db).GetProfile(context.Background(), "nonexistent-profile-id")
	require.Error(t, err)
}

// The array columns must survive the driver: it returns text[] as "{a,b}".
func TestProfileRepository_ReadsArrayColumns(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()

	id := "array-columns-" + uuid.NewString()
	_, err := db.ExecContext(ctx, `
		INSERT INTO scan_profiles (id, name, os_family, os_pattern, ports, scan_type, scripts, priority)
		VALUES ($1, $1, $2, $3, '22,80', 'connect', $4, 70)`,
		id, pq.Array([]string{"linux", "freebsd"}), pq.Array([]string{".*Ubuntu.*"}),
		pq.Array([]string{"ssh-hostkey", "banner"}))
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM scan_profiles WHERE id = $1`, id) })

	repo := NewProfileRepository(db)
	check := func(t *testing.T, profile *ScanProfile) {
		t.Helper()
		assert.Equal(t, pq.StringArray{"linux", "freebsd"}, profile.OSFamily)
		assert.Equal(t, pq.StringArray{".*Ubuntu.*"}, profile.OSPattern)
		assert.Equal(t, pq.StringArray{"ssh-hostkey", "banner"}, profile.Scripts)
		assert.Equal(t, 70, profile.Priority)
	}

	got, err := repo.GetProfile(ctx, id)
	require.NoError(t, err)
	check(t, got)

	all, _, err := repo.ListProfiles(ctx, ProfileFilters{}, 0, 1000)
	require.NoError(t, err)
	for _, profile := range all {
		if profile.ID == id {
			check(t, profile)
			return
		}
	}
	t.Fatalf("profile %s missing from the list", id)
}

// description is nullable; the catalog used by profile selection must still
// read such a profile instead of failing every lookup (#1273).
func TestProfileCatalog_ReadsProfileWithoutDescription(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()

	id := "no-description-" + uuid.NewString()
	_, err := db.ExecContext(ctx, `
		INSERT INTO scan_profiles (id, name, os_family, ports, scan_type, priority)
		VALUES ($1, $1, $2, '22', 'connect', 10)`, id, pq.Array([]string{"linux"}))
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM scan_profiles WHERE id = $1`, id) })

	catalog := NewProfileCatalog(db)
	got, err := catalog.GetByID(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, got.Description)

	contains := func(profiles []*ScanProfile) bool {
		for _, profile := range profiles {
			if profile.ID == id {
				return true
			}
		}
		return false
	}
	all, err := catalog.ListByPriority(ctx)
	require.NoError(t, err)
	assert.True(t, contains(all), "ListByPriority must include the profile")

	linux, err := catalog.ListForOSFamily(ctx, "linux")
	require.NoError(t, err)
	assert.True(t, contains(linux), "ListForOSFamily must include the profile")
}

func TestProfileRepository_UpdateProfile_MergesOptions(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	profileRepo := NewProfileRepository(db)

	profile, err := profileRepo.CreateProfile(ctx, CreateProfileInput{
		Name:     "test-profile-merge-" + uuid.NewString(),
		ScanType: "connect",
		Ports:    "22",
		Options: map[string]interface{}{
			"max_retries":  3,
			"host_timeout": "30s",
			"os_detection": true,
			"udp_scan":     true,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = profileRepo.DeleteProfile(ctx, profile.ID) })

	storedOptions := func() map[string]any {
		t.Helper()
		got, err := profileRepo.GetProfile(ctx, profile.ID)
		require.NoError(t, err)
		var opts map[string]any
		require.NoError(t, json.Unmarshal(got.Options, &opts))
		return opts
	}

	// An update without options leaves them as they are.
	name := profile.Name + "-renamed"
	_, err = profileRepo.UpdateProfile(ctx, profile.ID, UpdateProfileInput{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"max_retries": float64(3), "host_timeout": "30s", "os_detection": true, "udp_scan": true,
	}, storedOptions())

	// An update that changes one option keeps the others.
	_, err = profileRepo.UpdateProfile(ctx, profile.ID, UpdateProfileInput{
		Options: map[string]interface{}{"udp_scan": false, "max_rate_pps": 100},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"max_retries": float64(3), "host_timeout": "30s", "os_detection": true,
		"udp_scan": false, "max_rate_pps": float64(100),
	}, storedOptions())
}

func TestProfileRepository_UpdateProfile_OptionsOnNullColumn(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	profileRepo := NewProfileRepository(db)

	profile, err := profileRepo.CreateProfile(ctx, CreateProfileInput{
		Name: "test-profile-null-options-" + uuid.NewString(), ScanType: "connect", Ports: "22",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = profileRepo.DeleteProfile(ctx, profile.ID) })
	_, err = db.ExecContext(ctx, "UPDATE scan_profiles SET options = NULL WHERE id = $1", profile.ID)
	require.NoError(t, err)

	_, err = profileRepo.UpdateProfile(ctx, profile.ID, UpdateProfileInput{
		Options: map[string]interface{}{"os_detection": true},
	})
	require.NoError(t, err)

	got, err := profileRepo.GetProfile(ctx, profile.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"os_detection": true}`, string(got.Options))
}

func TestProfileRepository_UpdateBuiltIn_Rejected(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	// Find a built-in profile (seeded by migrations).
	var builtInID string
	err := db.QueryRowContext(ctx,
		"SELECT id FROM scan_profiles WHERE built_in = true LIMIT 1").Scan(&builtInID)
	if err != nil {
		t.Skip("no built-in profiles found, skipping")
	}

	ports := "9999"
	_, err = NewProfileRepository(db).UpdateProfile(ctx, builtInID, UpdateProfileInput{Ports: &ports})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "built-in")
}

func TestProfileRepository_DeleteBuiltIn_Rejected(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	var builtInID string
	err := db.QueryRowContext(ctx,
		"SELECT id FROM scan_profiles WHERE built_in = true LIMIT 1").Scan(&builtInID)
	if err != nil {
		t.Skip("no built-in profiles found, skipping")
	}

	err = NewProfileRepository(db).DeleteProfile(ctx, builtInID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "built-in")
}

// ── Schedule repository ───────────────────────────────────────────────────────

func TestScheduleRepository_CRUD(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	scheduleRepo := NewScheduleRepository(db)

	// Create.
	schedule, err := scheduleRepo.CreateSchedule(ctx, CreateScheduleInput{
		Name:           "test-schedule-crud",
		JobType:        "discovery",
		CronExpression: "0 * * * *",
		Enabled:        true,
		JobConfig:      map[string]interface{}{"network": "10.0.0.0/24"},
	})
	require.NoError(t, err)
	require.NotNil(t, schedule)
	assert.Equal(t, "test-schedule-crud", schedule.Name)
	assert.Equal(t, "discovery", schedule.JobType)
	assert.True(t, schedule.Enabled)
	t.Cleanup(func() { _ = scheduleRepo.DeleteSchedule(ctx, schedule.ID) })

	// Get.
	got, err := scheduleRepo.GetSchedule(ctx, schedule.ID)
	require.NoError(t, err)
	assert.Equal(t, schedule.ID, got.ID)
	assert.Equal(t, "0 * * * *", got.CronExpression)

	// List.
	schedules, total, err := scheduleRepo.ListSchedules(ctx, ScheduleFilters{}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	var found bool
	for _, s := range schedules {
		if s.ID == schedule.ID {
			found = true
			break
		}
	}
	assert.True(t, found)

	// List with job_type filter.
	filtered, _, err := scheduleRepo.ListSchedules(ctx, ScheduleFilters{JobType: "discovery"}, 0, 100)
	require.NoError(t, err)
	for _, s := range filtered {
		assert.Equal(t, "discovery", s.JobType)
	}

	// Update.
	cron := "30 * * * *"
	updated, err := scheduleRepo.UpdateSchedule(ctx, schedule.ID, UpdateScheduleInput{CronExpression: &cron})
	require.NoError(t, err)
	assert.Equal(t, "30 * * * *", updated.CronExpression)

	// Disable / Enable.
	require.NoError(t, scheduleRepo.DisableSchedule(ctx, schedule.ID))
	disabled, err := scheduleRepo.GetSchedule(ctx, schedule.ID)
	require.NoError(t, err)
	assert.False(t, disabled.Enabled)

	require.NoError(t, scheduleRepo.EnableSchedule(ctx, schedule.ID))
	enabled, err := scheduleRepo.GetSchedule(ctx, schedule.ID)
	require.NoError(t, err)
	assert.True(t, enabled.Enabled)

	// Delete.
	require.NoError(t, scheduleRepo.DeleteSchedule(ctx, schedule.ID))
	_, err = scheduleRepo.GetSchedule(ctx, schedule.ID)
	require.Error(t, err)
}

// A schedule names the network it targets, by the network_id in its config,
// on every read and write; updated_at moves on each change.
func TestScheduleRepository_NetworkNameAndUpdatedAt(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	scheduleRepo := NewScheduleRepository(db)

	var networkID string
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO networks (name, cidr, discovery_method, is_active, scan_enabled)
		 VALUES ('sched-net-name-test', '10.123.0.0/24', 'tcp', true, true) RETURNING id::text`,
	).Scan(&networkID))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", networkID) })

	created, err := scheduleRepo.CreateSchedule(ctx, CreateScheduleInput{
		Name: "test-schedule-network-name", JobType: "scan", CronExpression: "0 * * * *",
		Enabled: true, JobConfig: map[string]interface{}{"network_id": networkID},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = scheduleRepo.DeleteSchedule(ctx, created.ID) })
	assert.Equal(t, "sched-net-name-test", created.NetworkName, "create returns the network's name")
	assert.False(t, created.UpdatedAt.IsZero(), "a new schedule has an updated_at")

	got, err := scheduleRepo.GetSchedule(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "sched-net-name-test", got.NetworkName)

	listed, _, err := scheduleRepo.ListSchedules(ctx, ScheduleFilters{SortBy: "name"}, 0, 500)
	require.NoError(t, err)
	var fromList *Schedule
	for _, s := range listed {
		if s.ID == created.ID {
			fromList = s
		}
	}
	require.NotNil(t, fromList)
	assert.Equal(t, "sched-net-name-test", fromList.NetworkName)

	// Age updated_at first, so the assertion proves the update set it.
	_, err = db.ExecContext(ctx,
		"UPDATE scheduled_jobs SET updated_at = NOW() - INTERVAL '1 day' WHERE id = $1", created.ID)
	require.NoError(t, err)
	cron := "15 * * * *"
	updated, err := scheduleRepo.UpdateSchedule(ctx, created.ID, UpdateScheduleInput{CronExpression: &cron})
	require.NoError(t, err)
	assert.Equal(t, "sched-net-name-test", updated.NetworkName, "update returns the network's name")
	assert.WithinDuration(t, time.Now(), updated.UpdatedAt, time.Minute, "update moves updated_at")

	noNetwork, err := scheduleRepo.CreateSchedule(ctx, CreateScheduleInput{
		Name: "test-schedule-no-network", JobType: "smart_scan", CronExpression: "0 * * * *",
		JobConfig: map[string]interface{}{"limit": 5},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = scheduleRepo.DeleteSchedule(ctx, noNetwork.ID) })
	assert.Empty(t, noNetwork.NetworkName)
}

func TestScheduleRepository_GetSchedule_NotFound(t *testing.T) {
	db := connectTestDB(t)

	_, err := NewScheduleRepository(db).GetSchedule(context.Background(), uuid.New())
	require.Error(t, err)
}

func TestScheduleRepository_UpdateSchedule_NotFound(t *testing.T) {
	db := connectTestDB(t)

	name := "ghost"
	_, err := NewScheduleRepository(db).UpdateSchedule(
		context.Background(), uuid.New(), UpdateScheduleInput{Name: &name})
	require.Error(t, err)
}

func TestScheduleRepository_DeleteSchedule_NotFound(t *testing.T) {
	db := connectTestDB(t)

	err := NewScheduleRepository(db).DeleteSchedule(context.Background(), uuid.New())
	require.Error(t, err)
}

// ── Discovery job repository ──────────────────────────────────────────────────

func TestDiscoveryJobRepository_CRUD(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	discoveryRepo := NewDiscoveryRepository(db)

	// Create.
	job, err := discoveryRepo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
		Networks: []string{"10.10.0.0/24"},
		Method:   "tcp",
	})
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.NotEqual(t, uuid.Nil, job.ID)
	assert.Equal(t, "pending", job.Status)
	t.Cleanup(func() { _ = discoveryRepo.DeleteDiscoveryJob(ctx, job.ID) })

	// Get.
	got, err := discoveryRepo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, job.ID, got.ID)
	assert.Equal(t, "tcp", got.Method)

	// List.
	jobs, total, err := discoveryRepo.ListDiscoveryJobs(ctx, DiscoveryFilters{}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	var found bool
	for _, j := range jobs {
		if j.ID == job.ID {
			found = true
			break
		}
	}
	assert.True(t, found)

	// List with filters.
	filtered, _, err := discoveryRepo.ListDiscoveryJobs(ctx, DiscoveryFilters{Status: "pending"}, 0, 100)
	require.NoError(t, err)
	for _, j := range filtered {
		assert.Equal(t, "pending", j.Status)
	}

	// Start → running.
	require.NoError(t, discoveryRepo.StartDiscoveryJob(ctx, job.ID))
	running, err := discoveryRepo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", running.Status)

	// Stop → failed.
	require.NoError(t, discoveryRepo.StopDiscoveryJob(ctx, job.ID, "stopped by user"))
	stopped, err := discoveryRepo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, "failed", stopped.Status)
	require.NotNil(t, stopped.ErrorMessage, "stop records its reason")
	assert.Equal(t, "stopped by user", *stopped.ErrorMessage)

	// The updated_at trigger stamps every UPDATE.
	assert.False(t, job.UpdatedAt.IsZero(), "created job has no updated_at")
	assert.True(t, running.UpdatedAt.After(job.UpdatedAt), "start did not advance updated_at")
	assert.True(t, stopped.UpdatedAt.After(running.UpdatedAt), "stop did not advance updated_at")

	// Update.
	now := time.Now().UTC()
	hostsDiscovered := 5
	hostsResponsive := 3
	updated, err := discoveryRepo.UpdateDiscoveryJob(ctx, job.ID, UpdateDiscoveryJobInput{
		HostsDiscovered: &hostsDiscovered,
		HostsResponsive: &hostsResponsive,
		CompletedAt:     &now,
	})
	require.NoError(t, err)
	assert.Equal(t, 5, updated.HostsDiscovered)
	assert.Equal(t, 3, updated.HostsResponsive)
	assert.True(t, updated.UpdatedAt.After(stopped.UpdatedAt), "update did not advance updated_at")

	// Delete.
	require.NoError(t, discoveryRepo.DeleteDiscoveryJob(ctx, job.ID))
	_, err = discoveryRepo.GetDiscoveryJob(ctx, job.ID)
	require.Error(t, err)
}

func TestDiscoveryJobRepository_GetDiscoveryJob_NotFound(t *testing.T) {
	db := connectTestDB(t)

	_, err := NewDiscoveryRepository(db).GetDiscoveryJob(context.Background(), uuid.New())
	require.Error(t, err)
}

func TestDiscoveryJobRepository_DeleteDiscoveryJob_NotFound(t *testing.T) {
	db := connectTestDB(t)

	err := NewDiscoveryRepository(db).DeleteDiscoveryJob(context.Background(), uuid.New())
	require.Error(t, err)
}

// ── Host repository (extended) ────────────────────────────────────────────────

func TestHostRepository_ListActiveHosts(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	ip := IPAddr{IP: net.ParseIP("203.0.113.50")}
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.50")

	repo := NewHostRepository(db)
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID:        uuid.New(),
		IPAddress: ip,
		Status:    HostStatusUp,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.50")
	})

	hosts, _, err := repo.ListHosts(ctx, &HostFilters{Status: HostStatusUp, Search: ip.String()}, 0, 10)
	require.NoError(t, err)

	var found bool
	for _, h := range hosts {
		if h.IPAddress.String() == "203.0.113.50" {
			found = true
			assert.Equal(t, HostStatusUp, h.Status)
			break
		}
	}
	assert.True(t, found, "newly inserted host should appear in ListActiveHosts")
}

func TestHostRepository_ListHosts(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	ip := IPAddr{IP: net.ParseIP("203.0.113.51")}
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.51")

	repo := NewHostRepository(db)
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID:        uuid.New(),
		IPAddress: ip,
		Status:    HostStatusUp,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.51")
	})

	hosts, total, err := NewHostRepository(db).ListHosts(ctx, &HostFilters{}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	assert.GreaterOrEqual(t, len(hosts), 1)
}

func TestHostRepository_CreateGetUpdateDelete(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.52")

	// CreateHost.
	host, err := NewHostRepository(db).CreateHost(ctx, CreateHostInput{
		IPAddress: "203.0.113.52",
		Status:    "up",
	})
	require.NoError(t, err)
	require.NotNil(t, host)
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", "203.0.113.52")
	})

	// GetHost.
	got, err := NewHostRepository(db).GetHost(ctx, host.ID)
	require.NoError(t, err)
	assert.Equal(t, host.ID, got.ID)
	assert.Equal(t, "up", got.Status)

	// UpdateHost.
	status := "down"
	updated, err := NewHostRepository(db).UpdateHost(ctx, host.ID, UpdateHostInput{Status: &status})
	require.NoError(t, err)
	assert.Equal(t, "down", updated.Status)

	// DeleteHost.
	require.NoError(t, NewHostRepository(db).DeleteHost(ctx, host.ID))
	_, err = NewHostRepository(db).GetHost(ctx, host.ID)
	require.Error(t, err)
}

func TestHostRepository_GetHost_NotFound(t *testing.T) {
	db := connectTestDB(t)

	_, err := NewHostRepository(db).GetHost(context.Background(), uuid.New())
	require.Error(t, err)
}

// ── Additional ScanRepository tests ──────────────────────────────────────────

// Scans of the same bare IP are stored unlinked and create no network.
func TestScanRepository_CreateScan_HostTargetsUnlinked(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	for _, name := range []string{"host-target-test-1", "host-target-test-2"} {
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: []string{"10.201.0.1"}, ScanType: "connect", Ports: "80",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })
		assert.False(t, scanNetworkID(t, db, scan.ID).Valid, "%s is not linked to a network", name)
	}
}

// scanNetworkID returns a scan job's network_id.
func scanNetworkID(t *testing.T, db *DB, scanID uuid.UUID) uuid.NullUUID {
	t.Helper()
	var networkID uuid.NullUUID
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT network_id FROM scan_jobs WHERE id = $1", scanID).Scan(&networkID))
	return networkID
}

// insertTestNetwork registers a network for a test and removes it afterward.
func insertTestNetwork(t *testing.T, db *DB, name, cidr string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, discovery_method, is_active, scan_enabled, scan_ports, scan_type)
		VALUES ($1, $2, $3, 'tcp', true, true, '80', 'connect')`, id, name, cidr)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", id) })
	return id
}

// countNetworksOverlapping returns how many networks overlap cidr.
func countNetworksOverlapping(t *testing.T, db *DB, cidr string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM networks WHERE cidr && $1::cidr", cidr).Scan(&n))
	return n
}

// A scan of a range inside a registered network is stored unlinked and
// creates no network, so deleting the network leaves the scan (#1280).
func TestScanRepository_CreateScan_CIDRInsideRegisteredNetwork(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	require.Zero(t, countNetworksOverlapping(t, db, "198.18.0.0/23"), "stale networks in 198.18.0.0/23")
	lab := insertTestNetwork(t, db, "adhoc-test-lab", "198.18.0.0/23")

	scan, err := repo.CreateScan(ctx, CreateScanInput{
		Name:     "adhoc-test-inside",
		Targets:  []string{"198.18.1.248/29", "198.18.0.7"},
		ScanType: "connect",
		Ports:    "80",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })

	assert.False(t, scanNetworkID(t, db, scan.ID).Valid, "scan is not linked to a network")
	assert.Equal(t, 1, countNetworksOverlapping(t, db, "198.18.0.0/23"), "no network was created")

	// Deleting the network leaves this ad-hoc scan pending and unlinked.
	_, err = db.ExecContext(ctx, "DELETE FROM networks WHERE id = $1", lab)
	require.NoError(t, err)

	got, err := repo.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "adhoc-test-inside", got.Name)
	assert.Equal(t, []string{"198.18.1.248/29", "198.18.0.7"}, got.Targets)
	assert.Equal(t, "connect", got.ScanType)
	assert.Equal(t, "80", got.Ports)
}

// A scan of a range outside every registered network is stored unlinked and
// still reads back with its own name and targets (#1280).
func TestScanRepository_CreateScan_CIDROutsideEveryNetwork(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	const target = "198.18.8.0/29"
	require.Zero(t, countNetworksOverlapping(t, db, target), "stale networks overlap "+target)

	// A network next to the target but not containing it must not be picked.
	insertTestNetwork(t, db, "adhoc-test-neighbor", "198.18.9.0/24")

	scan, err := repo.CreateScan(ctx, CreateScanInput{
		Name:        "adhoc-test-outside",
		Description: "outside every network",
		Targets:     []string{target},
		ScanType:    "syn",
		Ports:       "22,443",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })

	assert.False(t, scanNetworkID(t, db, scan.ID).Valid, "scan is not linked to a network")
	assert.Zero(t, countNetworksOverlapping(t, db, target), "no network was created")

	got, err := repo.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "adhoc-test-outside", got.Name)
	assert.Equal(t, "outside every network", got.Description)
	assert.Equal(t, []string{target}, got.Targets)
	assert.Equal(t, "syn", got.ScanType)
	assert.Equal(t, "22,443", got.Ports)

	scans, _, err := repo.ListScans(ctx, ScanFilters{ScanType: "syn"}, 0, 1000)
	require.NoError(t, err)
	var listed *Scan
	for _, s := range scans {
		if s.ID == scan.ID {
			listed = s
		}
	}
	require.NotNil(t, listed, "unlinked scan is listed")
	assert.Equal(t, "adhoc-test-outside", listed.Name)
	assert.Equal(t, []string{target}, listed.Targets)
}

func TestScanRepository_CreateScan_MultipleTargets(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	name := "multi-target-test-" + uuid.NewString()
	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     name,
		Targets:  []string{"10.202.0.1", "10.202.0.2"},
		ScanType: "connect",
		Ports:    "80",
	})
	require.NoError(t, err)
	require.NotNil(t, scan)
	t.Cleanup(func() {
		_, err := db.ExecContext(ctx, `DELETE FROM scan_jobs WHERE execution_details->>'name' = $1`, name)
		assert.NoError(t, err)
	})

	// The PR fix creates exactly ONE scan_job regardless of target count.
	// The full target list is stored in execution_details["scan_targets"].
	var count int
	err = db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE execution_details->>'name' = $1`, name).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "multi-target scan must produce exactly one scan_job")

	// GetScan must return all original targets, not just the primary network CIDR.
	got, err := NewScanRepository(db).GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"10.202.0.1", "10.202.0.2"}, got.Targets)
}

func TestScanRepository_ListScans_WithScanTypeFilter(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
		Name:     "filter-scan-type-test",
		Targets:  []string{"10.203.0.1"},
		ScanType: "connect",
		Ports:    "80",
	})
	require.NoError(t, err)
	require.NotNil(t, scan)
	t.Cleanup(func() { _ = NewScanRepository(db).DeleteScan(ctx, scan.ID) })

	scans, total, err := NewScanRepository(db).ListScans(ctx, ScanFilters{ScanType: "connect"}, 0, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	assert.GreaterOrEqual(t, len(scans), 1)

	var found bool
	for _, s := range scans {
		if s.ID == scan.ID {
			found = true
			break
		}
	}
	assert.True(t, found, "created scan should appear in ListScans with scan_type filter")
}

func TestScanRepository_ListScans_SourceSearchAndResults(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	// A prefix unique to this run keeps rows left by other runs out of the results.
	prefix := "insight-" + uuid.NewString()[:8]
	mk := func(name, target, source string) *Scan {
		src := source
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: []string{target}, ScanType: "connect", Ports: "80", Source: &src,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })
		return scan
	}
	manual := mk(prefix+"-manual", "10.211.0.1", ScanSourceAPI)
	smart := mk(prefix+"-smart", "10.211.0.2", ScanSourceAuto)
	sched := mk(prefix+"-sched", "10.211.0.3", ScanSourceScheduled)
	unrecorded := mk(prefix+"-old", "10.211.0.4", ScanSourceAPI)
	_, err := db.ExecContext(ctx, `UPDATE scan_jobs SET source = NULL WHERE id = $1`, unrecorded.ID)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx,
		`UPDATE scan_jobs SET scan_stats = '{"hosts_up": 3}' WHERE id = $1`, manual.ID)
	require.NoError(t, err)

	ids := func(f ScanFilters) map[uuid.UUID]*Scan {
		f.Search = prefix
		got, _, err := repo.ListScans(ctx, f, 0, 100)
		require.NoError(t, err)
		out := map[uuid.UUID]*Scan{}
		for _, s := range got {
			out[s.ID] = s
		}
		return out
	}

	all := ids(ScanFilters{})
	assert.Len(t, all, 4, "name search finds all four")
	assert.Nil(t, all[unrecorded.ID].Source, "a scan from before sources were recorded has none")
	require.NotNil(t, all[manual.ID].HostsUp)
	assert.Equal(t, 3, *all[manual.ID].HostsUp)
	assert.Nil(t, all[smart.ID].HostsUp)
	assert.Equal(t, 0, *all[smart.ID].OpenPorts)
	assert.Equal(t, ScanSourceAuto, *all[smart.ID].Source)

	manualOnly := ids(ScanFilters{HideAutomatic: true})
	assert.Len(t, manualOnly, 2, "hide automatic keeps api scans and those without a source")
	assert.Contains(t, manualOnly, manual.ID)
	assert.Contains(t, manualOnly, unrecorded.ID)

	onlySched := ids(ScanFilters{Source: ScanSourceScheduled})
	assert.Len(t, onlySched, 1)
	assert.Contains(t, onlySched, sched.ID)

	byTarget, _, err := repo.ListScans(ctx, ScanFilters{Search: "10.211.0.2"}, 0, 100)
	require.NoError(t, err)
	targetIDs := make([]uuid.UUID, 0, len(byTarget))
	for _, s := range byTarget {
		targetIDs = append(targetIDs, s.ID)
	}
	assert.Contains(t, targetIDs, smart.ID, "target search finds the scan")

	byName, _, err := repo.ListScans(ctx, ScanFilters{Search: strings.ToUpper(prefix) + "-SMART"}, 0, 100)
	require.NoError(t, err)
	require.Len(t, byName, 1)
	assert.Equal(t, smart.ID, byName[0].ID)
}

func TestMigration051_BackfillsScheduledScanSource(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	sqlText, err := os.ReadFile("051_backfill_scheduled_scan_source.sql")
	require.NoError(t, err)

	created := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	insert := func(source *string, started *time.Time) uuid.UUID {
		id := uuid.New()
		status := "completed"
		if started == nil {
			status = "pending"
		}
		_, err := db.ExecContext(ctx,
			`INSERT INTO scan_jobs (id, status, created_at, started_at, source) VALUES ($1, $2, $3, $4, $5)`,
			id, status, created, started, source)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, id) })
		return id
	}
	before, after := created.Add(-time.Minute), created.Add(time.Minute)
	api, auto := ScanSourceAPI, ScanSourceAuto
	scheduledRun := insert(nil, &before) // inserted after the run: started before created
	apiScan := insert(nil, &after)       // queued, then started
	neverStarted := insert(nil, nil)
	autoRun := insert(&auto, &before) // already has a source
	apiRun := insert(&api, &before)

	_, err = db.ExecContext(ctx, string(sqlText))
	require.NoError(t, err)

	sourceOf := func(id uuid.UUID) *string {
		var s *string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT source FROM scan_jobs WHERE id = $1`, id).Scan(&s))
		return s
	}
	got := sourceOf(scheduledRun)
	require.NotNil(t, got)
	assert.Equal(t, ScanSourceScheduled, *got)
	assert.Nil(t, sourceOf(apiScan), "started after it was created")
	assert.Nil(t, sourceOf(neverStarted), "never started")
	assert.Equal(t, ScanSourceAuto, *sourceOf(autoRun), "an existing source is kept")
	assert.Equal(t, ScanSourceAPI, *sourceOf(apiRun), "an existing source is kept")
}

// ── Additional HostRepository tests ──────────────────────────────────────────

// TestHostRepository_GetHostScans checks which scan jobs a host's scan
// history lists: each one that included the host, once, even on a network
// with schedules, and none that only scanned its neighbors.
func TestHostRepository_GetHostScans(t *testing.T) {
	db := newHostScratchDB(t)

	ctx := context.Background()
	const (
		cidr       = "198.51.100.128/26"
		ipA        = "198.51.100.130"
		ipB        = "198.51.100.131" // A's neighbor in the same network
		ipC        = "2001:db8::1:5"  // outside the network
		namePrefix = "host-scans-test-"
	)

	hostRepo := NewHostRepository(db)
	hosts := map[string]uuid.UUID{ipA: uuid.New(), ipB: uuid.New(), ipC: uuid.New()}
	for ip, id := range hosts {
		require.NoError(t, hostRepo.CreateOrUpdate(ctx, &Host{
			ID:        id,
			IPAddress: IPAddr{IP: net.ParseIP(ip)},
			Status:    HostStatusUp,
		}))
	}

	networkID := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES (
			$1, $2, $3,
			'tcp', false, false, 0, '80', 'connect'
		)`,
		networkID, namePrefix+"net", cidr)
	require.NoError(t, err)

	// Two schedules on the network: the old query listed each of its scans
	// once per schedule and failed to read the UUID schedule id.
	for _, name := range []string{namePrefix + "a", namePrefix + "b"} {
		_, err := db.ExecContext(ctx, `
			INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, enabled)
			VALUES ($1, $2, 'scan', '0 * * * *', jsonb_build_object('network_id', $3::text), true)`,
			uuid.New(), name, networkID.String())
		require.NoError(t, err)
	}

	// insertJob inserts a scan job directly, so each case controls exactly
	// what the job records. A nil details leaves execution_details NULL, as
	// ad-hoc (scheduler and CLI) jobs do.
	insertJob := func(name string, network *uuid.UUID, details map[string]any) uuid.UUID {
		t.Helper()
		var detailsArg any
		if details != nil {
			details["name"] = namePrefix + name
			raw, err := json.Marshal(details)
			require.NoError(t, err)
			detailsArg = string(raw)
		}
		id := uuid.New()
		_, err := db.ExecContext(ctx, `
			INSERT INTO scan_jobs (id, network_id, status, execution_details)
			VALUES ($1, $2, 'pending', $3::jsonb)`, id, network, detailsArg)
		require.NoError(t, err)
		return id
	}

	cases := []struct {
		name string
		// job creates the case's scan job and returns its id.
		job func(name string) uuid.UUID
		// want lists the hosts whose history must include the job.
		want []string
	}{
		{
			name: "ad-hoc job with port results for A",
			job: func(name string) uuid.UUID {
				id := insertJob(name, &networkID, nil)
				_, err := db.ExecContext(ctx,
					"INSERT INTO port_scans (job_id, host_id, port, state) VALUES ($1, $2, 22, 'open')",
					id, hosts[ipA])
				require.NoError(t, err)
				return id
			},
			want: []string{ipA},
		},
		{
			// Its network is only the one containing whatever it scanned.
			name: "ad-hoc job on the network with no port results",
			job:  func(name string) uuid.UUID { return insertJob(name, &networkID, nil) },
			want: nil,
		},
		{
			name: "bare IP target",
			job: func(name string) uuid.UUID {
				return insertJob(name, nil, map[string]any{"scan_targets": []string{ipA}})
			},
			want: []string{ipA},
		},
		{
			name: "CIDR target",
			job: func(name string) uuid.UUID {
				return insertJob(name, nil, map[string]any{"scan_targets": []string{"198.51.100.128/27"}})
			},
			want: []string{ipA, ipB},
		},
		{
			name: "non-canonical IPv6 target",
			job: func(name string) uuid.UUID {
				return insertJob(name, nil, map[string]any{"scan_targets": []string{"2001:DB8:0::1:5"}})
			},
			want: []string{ipC},
		},
		{
			// Hostnames are not resolved; only port results would tie them
			// to a host.
			name: "hostname target",
			job: func(name string) uuid.UUID {
				return insertJob(name, nil, map[string]any{"scan_targets": []string{"host-a.example"}})
			},
			want: nil,
		},
		{
			// A CreateScan network scan from before scan_targets was always
			// stored: its target was the network's CIDR.
			name: "network fallback without scan_targets",
			job: func(name string) uuid.UUID {
				return insertJob(name, &networkID, map[string]any{"ports": "22"})
			},
			want: []string{ipA, ipB},
		},
		{
			// StartNetworkScan links the network but targets its up hosts.
			name: "network scan of its one up host",
			job: func(name string) uuid.UUID {
				scan, err := NewScanRepository(db).CreateScan(ctx, CreateScanInput{
					Name:      namePrefix + name,
					Targets:   []string{ipA},
					ScanType:  "connect",
					Ports:     "22",
					NetworkID: &networkID,
				})
				require.NoError(t, err)
				return scan.ID
			},
			want: []string{ipA},
		},
	}

	wantByHost := map[string][]uuid.UUID{ipA: {}, ipB: {}, ipC: {}}
	for _, tc := range cases {
		id := tc.job(tc.name)
		for _, ip := range tc.want {
			wantByHost[ip] = append(wantByHost[ip], id)
		}
	}

	for ip, want := range wantByHost {
		scans, total, err := hostRepo.GetHostScans(ctx, hosts[ip], 0, 100)
		require.NoError(t, err, ip)
		got := make([]uuid.UUID, 0, len(scans))
		for _, s := range scans {
			assert.Nil(t, s.ScheduleID, "scan_jobs records no schedule")
			got = append(got, s.ID)
		}
		assert.ElementsMatch(t, want, got, "scans listed for %s", ip)
		assert.Equal(t, int64(len(want)), total, "scan count for %s", ip)
	}
}

// TestHostRepository_GetHostScans_MatchesScanList checks that a host's scan
// history returns the same data as the scans list for a scan with several
// targets and for a failed scan.
func TestHostRepository_GetHostScans_MatchesScanList(t *testing.T) {
	db := newHostScratchDB(t)
	ctx := context.Background()
	const (
		ip   = "203.0.113.171"
		name = "host-scans-parity-"
	)

	hostID := uuid.New()
	hostRepo := NewHostRepository(db)
	require.NoError(t, hostRepo.CreateOrUpdate(ctx, &Host{
		ID: hostID, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: HostStatusUp,
	}))

	scanRepo := NewScanRepository(db)
	multi, err := scanRepo.CreateScan(ctx, CreateScanInput{
		Name: name + "multi", Targets: []string{ip, "203.0.113.172", "203.0.113.173"},
		ScanType: "syn", Ports: "22,80",
	})
	require.NoError(t, err)
	failed, err := scanRepo.CreateScan(ctx, CreateScanInput{
		Name: name + "failed", Targets: []string{ip}, ScanType: "connect", Ports: "443",
	})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE scan_jobs SET status = 'completed', started_at = now() - interval '2 minutes',
		completed_at = now() - interval '1 minute' WHERE id = $1`, multi.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE scan_jobs SET status = 'failed', started_at = now() - interval '1 minute',
		completed_at = now(), error_message = 'nmap exited 1' WHERE id = $1`, failed.ID)
	require.NoError(t, err)

	listed, _, err := scanRepo.ListScans(ctx, ScanFilters{}, 0, 500)
	require.NoError(t, err)
	byID := map[uuid.UUID]*Scan{}
	for _, s := range listed {
		byID[s.ID] = s
	}

	hosted, total, err := hostRepo.GetHostScans(ctx, hostID, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, hosted, 2)
	for _, h := range hosted {
		want, ok := byID[h.ID]
		require.True(t, ok, "scan %s missing from the scans list", h.ID)
		assert.Equal(t, want, h, "scan %s reads differently in host history", h.ID)
	}
	for _, h := range hosted {
		switch h.ID {
		case multi.ID:
			assert.Len(t, h.Targets, 3)
		case failed.ID:
			require.NotNil(t, h.ErrorMessage)
			assert.Equal(t, "nmap exited 1", *h.ErrorMessage)
		}
	}
}

// TestHostRepository_GetHostNetworks verifies that the derived membership view
// returns every registered network whose CIDR contains the host's IP, ordered
// by longest prefix first, and returns an empty (non-nil) slice when no network
// contains the host.
func TestHostRepository_GetHostNetworks(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()

	// Prophylactic cleanup from any prior failed run.
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = '10.77.0.5'::inet")
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = '198.51.100.5'::inet")
	_, _ = db.ExecContext(ctx,
		"DELETE FROM networks WHERE name IN ('hnm-slash16','hnm-slash24','hnm-unrelated')")

	hostRepo := NewHostRepository(db)

	// Host that is contained by two of three networks.
	containedID := uuid.New()
	require.NoError(t, hostRepo.CreateOrUpdate(ctx, &Host{
		ID:        containedID,
		IPAddress: IPAddr{IP: net.ParseIP("10.77.0.5")},
		Status:    HostStatusUp,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", containedID)
	})

	// Host that belongs to none of the registered networks.
	uncontainedID := uuid.New()
	require.NoError(t, hostRepo.CreateOrUpdate(ctx, &Host{
		ID:        uncontainedID,
		IPAddress: IPAddr{IP: net.ParseIP("198.51.100.5")},
		Status:    HostStatusUp,
	}))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", uncontainedID)
	})

	slash16 := uuid.New()
	slash24 := uuid.New()
	unrelated := uuid.New()
	_, err := db.ExecContext(ctx, `
		INSERT INTO networks (
			id, name, cidr,
			discovery_method, is_active, scan_enabled,
			scan_interval_seconds, scan_ports, scan_type
		) VALUES
		  ($1, 'hnm-slash16',   '10.77.0.0/16', 'tcp', true, true, 0, '22', 'connect'),
		  ($2, 'hnm-slash24',   '10.77.0.0/24', 'tcp', true, true, 0, '22', 'connect'),
		  ($3, 'hnm-unrelated', '192.168.44.0/24', 'tcp', true, true, 0, '22', 'connect')
	`, slash16, slash24, unrelated)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM networks WHERE id IN ($1,$2,$3)",
			slash16, slash24, unrelated)
	})

	got, err := hostRepo.GetHostNetworks(ctx, containedID)
	require.NoError(t, err)
	require.Len(t, got, 2, "contained host should match exactly two networks")
	assert.Equal(t, slash24, got[0].ID, "longest prefix (/24) must come first")
	assert.Equal(t, slash16, got[1].ID)

	empty, err := hostRepo.GetHostNetworks(ctx, uncontainedID)
	require.NoError(t, err)
	assert.NotNil(t, empty, "must return empty slice (not nil) for JSON [] encoding")
	assert.Empty(t, empty)
}

// ── Migrator tests ────────────────────────────────────────────────────────────

func TestMigrator_Reset(t *testing.T) {
	ctx := context.Background()

	// Reset drops every schema object, so run it on a throwaway database:
	// on the shared test database it would pull tables out from under tests
	// running concurrently in other packages.
	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}
	db, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()

	m := NewMigrator(db.DB)
	require.NoError(t, m.Up(ctx))

	// A table no migration creates: it must not survive the drop.
	_, err = db.ExecContext(ctx, "CREATE TABLE reset_marker (id int)")
	require.NoError(t, err)

	// Reset drops all schema objects and immediately re-applies all migrations
	// via the internal up(), so the schema is fully restored on return.
	require.NoError(t, m.Reset(ctx))

	var markerExists bool
	require.NoError(t, db.GetContext(ctx, &markerExists, "SELECT to_regclass('public.reset_marker') IS NOT NULL"))
	assert.False(t, markerExists, "Reset must drop every table in the public schema")

	// Reset must release the migration lock.
	conn, err := db.Connx(ctx)
	require.NoError(t, err)
	defer conn.Close()
	var acquired bool
	require.NoError(t, conn.GetContext(ctx, &acquired, "SELECT pg_try_advisory_lock($1)", migrationLockKey))
	assert.True(t, acquired, "migration lock still held after Reset")
	_, err = conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey)
	require.NoError(t, err)

	// After Reset the internal Up() has re-created every table.
	// Verify the networks table is present and all migrations are recorded.
	var exists bool
	err = db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT FROM information_schema.tables WHERE table_name='networks' AND table_schema='public')").
		Scan(&exists)
	require.NoError(t, err)
	assert.True(t, exists, "networks table should exist after Reset (Up is called internally)")

	// All migrations should be present in schema_migrations.
	var count int
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count)
	require.NoError(t, err)
	assert.Greater(t, count, 0, "schema_migrations should be populated after Reset")
}

// A scan on a CIDR whose networks row already exists keeps its own ports and
// scan type instead of reading the network's (#1202).
func TestScanRepository_CreateScan_ExistingNetworkKeepsScanSettings(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	repo := NewScanRepository(db)
	require.Zero(t, countNetworksOverlapping(t, db, "10.204.0.0/24"), "stale networks in 10.204.0.0/24")
	networkID := insertTestNetwork(t, db, "settings-first", "10.204.0.0/24")

	// A network scan (StartNetworkScan) passes the network it was started for.
	second, err := repo.CreateScan(ctx, CreateScanInput{
		Name: "settings-second", Targets: []string{"10.204.0.0/24"}, ScanType: "syn", Ports: "22,443",
		NetworkID: &networkID,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteScan(ctx, second.ID) })

	got, err := repo.GetScan(ctx, second.ID)
	require.NoError(t, err)
	assert.Equal(t, "syn", got.ScanType)
	assert.Equal(t, "22,443", got.Ports)

	// Updating a network-backed scan is visible through GetScan.
	newPorts := "8080"
	newName := "settings-second-renamed"
	updated, err := repo.UpdateScan(ctx, second.ID, UpdateScanInput{Ports: &newPorts, Name: &newName})
	require.NoError(t, err)
	assert.Equal(t, "8080", updated.Ports)
	assert.Equal(t, newName, updated.Name)

	// The linked network keeps its own name and settings (#1271).
	var netName, netPorts, netScanType string
	err = db.QueryRowContext(ctx, `
		SELECT n.name, n.scan_ports, n.scan_type FROM networks n
		JOIN scan_jobs sj ON sj.network_id = n.id
		WHERE sj.id = $1`, second.ID).Scan(&netName, &netPorts, &netScanType)
	require.NoError(t, err)
	assert.Equal(t, "settings-first", netName)
	assert.Equal(t, "80", netPorts)
	assert.Equal(t, "connect", netScanType)
}

// A scan's own scan type wins over its profile's, and the profile's run
// options round-trip through execution_details (#1202).
func TestScanRepository_CreateScan_ProfileOverrideAndRunOptions(t *testing.T) {
	db := connectTestDB(t)

	ctx := context.Background()
	repo := NewScanRepository(db)
	profileID := "linux-server" // built-in, scan_type syn

	retries := 2
	scan, err := repo.CreateScan(ctx, CreateScanInput{
		Name:      "profile-override-test",
		Targets:   []string{"10.205.0.1"},
		ScanType:  "connect",
		Ports:     "22",
		ProfileID: &profileID,
		RunOptions: &ScanRunOptions{
			Timing: "polite", Scripts: []string{"banner"}, MaxRetries: &retries, HostTimeout: 90 * time.Second,
			ExcludedIPs: []string{"10.205.0.2"},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })

	got, err := repo.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "connect", got.ScanType, "the scan's own scan_type must win over the profile's")
	require.NotNil(t, got.RunOptions)
	assert.Equal(t, "polite", got.RunOptions.Timing)
	assert.Equal(t, 90*time.Second, got.RunOptions.HostTimeout)
	assert.Equal(t, []string{"10.205.0.2"}, got.RunOptions.ExcludedIPs)
	assert.Equal(t, []string{"banner"}, got.RunOptions.Scripts)
	require.NotNil(t, got.RunOptions.MaxRetries)
	assert.Equal(t, 2, *got.RunOptions.MaxRetries)
}

// TestScanRepository_GetScanResults_PagesEveryRowOnce pins #1276: one scan
// writes many rows with the same scanned_at and port, so the results order
// needs unique tiebreakers or LIMIT/OFFSET pages overlap.
func TestScanRepository_GetScanResults_PagesEveryRowOnce(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(db)

	const (
		hostCount = 12
		pageSize  = 7
	)
	ips := make([]string, hostCount)
	for i := range ips {
		ips[i] = fmt.Sprintf("203.0.113.%d", 200+i)
	}
	_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = ANY($1::inet[])", pq.Array(ips))
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = ANY($1::inet[])", pq.Array(ips))
	})

	scan, err := repo.CreateScan(ctx, CreateScanInput{
		Name:     "test-scan-results-stable-order",
		Targets:  []string{ips[0]},
		ScanType: "connect",
		Ports:    "22,80",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteScan(ctx, scan.ID) })

	// Every row shares scanned_at, and every host has the same ports and
	// protocols, so (scanned_at, port) collides across hosts.
	scannedAt := time.Now().UTC().Truncate(time.Second)
	want := make(map[uuid.UUID]bool)
	for _, ip := range ips {
		var hostID uuid.UUID
		require.NoError(t, db.QueryRowContext(ctx,
			`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id`, ip,
		).Scan(&hostID))
		for _, port := range []int{22, 80} {
			for _, proto := range []string{"tcp", "udp"} {
				var id uuid.UUID
				require.NoError(t, db.QueryRowContext(ctx, `
					INSERT INTO port_scans (job_id, host_id, port, protocol, state, scanned_at)
					VALUES ($1, $2, $3, $4, 'open', $5) RETURNING id`,
					scan.ID, hostID, port, proto, scannedAt,
				).Scan(&id))
				want[id] = true
			}
		}
	}

	seen := make(map[uuid.UUID]int)
	for offset := 0; offset < len(want); offset += pageSize {
		page, total, err := repo.GetScanResults(ctx, scan.ID, offset, pageSize, "")
		require.NoError(t, err)
		assert.Equal(t, int64(len(want)), total)
		for _, r := range page {
			seen[r.ID]++
		}
	}

	assert.Len(t, seen, len(want), "every row must appear on some page")
	for id, n := range seen {
		assert.True(t, want[id], "unexpected row %s", id)
		assert.Equal(t, 1, n, "row %s appeared on %d pages", id, n)
	}
}

// A partial rescan only supersedes the (port, protocol) pairs it observed.
func TestListHostsLatestPortState(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(db)
	scans := NewScanRepository(db)
	const ip = "203.0.113.163"
	var id uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx,
		"INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id", ip).Scan(&id))
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id) })

	check := func(wantOpen, wantScans int) {
		t.Helper()
		listed, _, err := hosts.ListHosts(ctx, &HostFilters{Search: ip, SortBy: "open_ports"}, 0, 10)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, wantOpen, listed[0].OpenPorts)
		assert.Equal(t, wantScans, listed[0].ScanCount)
		detail, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		open := 0
		for _, p := range detail.Ports {
			if p.State == "open" {
				open++
			}
		}
		assert.Equal(t, wantOpen, open)
		// The list and the detail count the same host the same way.
		assert.Equal(t, listed[0].OpenPorts, detail.OpenPorts)
		assert.Equal(t, listed[0].ObservedPorts, detail.ObservedPorts)
		assert.Equal(t, len(detail.Ports), detail.ObservedPorts)
		assert.LessOrEqual(t, detail.OpenPorts, detail.ObservedPorts)
	}
	check(0, 0)
	for i, state := range []string{"open", "closed"} {
		job, err := scans.CreateScan(ctx, CreateScanInput{
			Name: "test-latest-port-state", Targets: []string{ip}, ScanType: "connect", Ports: "53,80",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = scans.DeleteScan(ctx, job.ID) })
		_, err = db.ExecContext(ctx, "UPDATE scan_jobs SET started_at=now(), status='completed' WHERE id=$1", job.ID)
		require.NoError(t, err)
		at := time.Now().UTC().Add(time.Duration(i-1) * time.Hour)
		_, err = db.ExecContext(ctx, `
			INSERT INTO port_scans (job_id,host_id,port,protocol,state,scanned_at)
			VALUES ($1,$2,53,'tcp',$3,$4), ($1,$2,80,'tcp','open',$4)`, job.ID, id, state, at)
		require.NoError(t, err)
		if i == 0 {
			_, err = db.ExecContext(ctx, `
				INSERT INTO port_scans (job_id,host_id,port,protocol,state,scanned_at)
				VALUES ($1,$2,53,'udp','open',$3),
            ($1,$2,53,NULL,'open',NULL),
            ($1,$2,81,NULL,'closed',NULL)`, job.ID, id, at)
			require.NoError(t, err)
		}
		check(3-i, i+1)
	}
}
