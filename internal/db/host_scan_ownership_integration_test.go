//go:build integration

package db

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	ownedScanIP      = "198.51.100.40"
	ownedScanNetwork = "198.51.100.0/24"
	ownedScanPage    = 2
)

// ownedScanJob is a target-only scan job: no port results or timings, so
// only its targets and its time decide whose history it belongs to.
type ownedScanJob struct {
	created time.Time
	started *time.Time // nil leaves the job pending
	details any        // nil stores a legacy job's network fallback
}

// TestGetHostScans_StoredOwnership checks that two host records which held
// the same address in turn each see only the target-only scans that started
// while they held it (#1484). Ownership runs from first_seen, inclusive, to
// retired_at, exclusive. A job that never started counts at its created_at.
func TestGetHostScans_StoredOwnership(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	handover := start.Add(10 * 24 * time.Hour)
	day, hour := 24*time.Hour, time.Hour
	at := func(d time.Duration) *time.Time { ts := handover.Add(d); return &ts }
	from := func(d time.Duration) *time.Time { ts := start.Add(d); return &ts }

	first, next := uuid.New(), uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, status, first_seen, last_seen, retired_at)
		VALUES ($1, $3, 'up', $4, $5, $5), ($2, $3, 'up', $5, $5, NULL)`,
		first, next, ownedScanIP, start, handover)
	require.NoError(t, err)
	networkID := insertDiscoveryTestNetwork(ctx, t, database, "owned-scans", ownedScanNetwork)

	ip := scanTargetDetails(ownedScanIP)
	cidr := scanTargetDetails(ownedScanNetwork)
	excluded := map[string]any{
		"scan_targets": []string{ownedScanNetwork},
		"run_options":  map[string]any{"excluded_ips": []string{ownedScanIP}},
	}
	insert := func(j ownedScanJob) uuid.UUID {
		return insertOwnedScanJob(ctx, t, database, networkID, j)
	}

	// Neither occupant: before the first, or the address was excluded.
	insert(ownedScanJob{created: start.Add(-day), started: from(-day), details: ip})
	insert(ownedScanJob{created: start.Add(3 * day), started: from(3 * day), details: excluded})
	insert(ownedScanJob{created: handover.Add(4 * day), started: at(4 * day), details: excluded})

	// The first occupant, newest first.
	firstWant := []uuid.UUID{
		insert(ownedScanJob{created: start.Add(5 * day), details: ip}), // never started
		insert(ownedScanJob{created: start.Add(2 * day), started: from(2 * day),
			details: scanTargetDetails(ownedScanIP, ownedScanNetwork)}), // both targets match: one row
		insert(ownedScanJob{created: start.Add(day), started: from(day)}),   // legacy network fallback
		insert(ownedScanJob{created: start, started: from(0), details: ip}), // at first_seen
	}
	// The next occupant, newest first. Two were queued under the first
	// occupant and started under the next: one exactly at the handover.
	nextWant := []uuid.UUID{
		insert(ownedScanJob{created: handover.Add(3 * day), details: ip}), // never started
		insert(ownedScanJob{created: handover.Add(2 * day), started: at(2 * day), details: cidr}),
		insert(ownedScanJob{created: handover.Add(day), started: at(day)}), // legacy network fallback
		insert(ownedScanJob{created: handover.Add(-hour), started: at(hour), details: cidr}),
		insert(ownedScanJob{created: handover.Add(-2 * hour), started: at(0), details: ip}),
	}

	assertOwnedScanPages(ctx, t, NewHostRepository(database), first, firstWant)
	assertOwnedScanPages(ctx, t, NewHostRepository(database), next, nextWant)
}

func scanTargetDetails(list ...string) map[string]any { return map[string]any{"scan_targets": list} }

func insertOwnedScanJob(
	ctx context.Context, t *testing.T, database *DB, networkID uuid.UUID, j ownedScanJob,
) uuid.UUID {
	t.Helper()
	id := uuid.New()
	status, details, network := "pending", []byte(`{"name":"legacy"}`), &networkID
	var completed *time.Time
	if j.started != nil {
		status, completed = "completed", j.started
	}
	if j.details != nil {
		var err error
		details, err = json.Marshal(j.details)
		require.NoError(t, err)
		network = nil
	}
	_, err := database.ExecContext(ctx, `INSERT INTO scan_jobs
		(id, network_id, status, created_at, started_at, completed_at, execution_details)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		id, network, status, j.created, j.started, completed, string(details))
	require.NoError(t, err)
	return id
}

// assertOwnedScanPages pages through the host's history and checks the
// total on every page, the order, an empty page past the end and that no
// job is listed twice.
func assertOwnedScanPages(ctx context.Context, t *testing.T, repo *HostRepository, host uuid.UUID, want []uuid.UUID) {
	t.Helper()
	got := make([]uuid.UUID, 0, len(want))
	seen := make(map[uuid.UUID]bool, len(want))
	for offset := 0; offset <= len(want); offset += ownedScanPage {
		page, total, err := repo.GetHostScans(ctx, host, offset, ownedScanPage)
		require.NoError(t, err)
		assert.Equal(t, int64(len(want)), total, "total at offset %d", offset)
		assert.NotNil(t, page, "page at offset %d", offset)
		for _, scan := range page {
			assert.False(t, seen[scan.ID], "job %s listed twice", scan.ID)
			seen[scan.ID] = true
			got = append(got, scan.ID)
		}
	}
	assert.Equal(t, want, got)

	past, total, err := repo.GetHostScans(ctx, host, len(want)+ownedScanPage, ownedScanPage)
	require.NoError(t, err)
	assert.Equal(t, int64(len(want)), total)
	assert.NotNil(t, past)
	assert.Empty(t, past)
}
