//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// A job can span a handover, or be the first evidence that creates a host.
// Its stored host IDs take precedence over the address's owner at start.
func TestHostScanEvidenceAcrossHandover(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	old := inventoryExec(t, database, `INSERT INTO hosts(ip_address, first_seen, retired_at)
		VALUES ($1, '2025-01-01', '2025-02-01') RETURNING id`, currentAddrIP)
	current := inventoryExec(t, database, `INSERT INTO hosts(ip_address, first_seen)
		VALUES ($1, '2025-02-01') RETURNING id`, currentAddrIP)
	neighbor := inventoryExec(t, database, `INSERT INTO hosts(ip_address, first_seen)
		VALUES ('192.0.2.85', '2025-01-01') RETURNING id`)
	repo := NewHostRepository(database)
	jobs := NewScanJobRepository(database)
	crossingJob := func() uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, `INSERT INTO scan_jobs
			(status, created_at, started_at, completed_at, execution_details)
			VALUES ('completed','2025-01-30','2025-01-31','2025-02-02',
			'{"scan_targets":["192.0.2.0/24"]}') RETURNING id`)
	}

	portJob, timingJob, sightingJob := crossingJob(), crossingJob(), crossingJob()
	inventoryPort(t, database, portJob, current, 80)
	inventoryPort(t, database, portJob, current, 443)
	require.NoError(t, jobs.RecordHostTiming(ctx, timingJob, current, 150, 2))
	require.NoError(t, repo.RecordServerScans(ctx, sightingJob, []ServerScanSighting{{
		HostID: current, ObservedIP: currentAddrIP, ObservedAt: time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC),
	}}))

	// Explicit evidence for both IDs must survive. Multiple evidence types
	// on one ID still produce only one history entry.
	both := crossingJob()
	inventoryPort(t, database, both, old, 80)
	inventoryPort(t, database, both, current, 443)
	require.NoError(t, jobs.RecordHostTiming(ctx, both, current, 250, 3))

	// A discovery run ID is in a different namespace from a scan job ID.
	otherKind := crossingJob()
	_, err = database.ExecContext(ctx, `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'discovery', $3, `+serverObserverSQL+`, now())`, current, currentAddrIP, otherKind)
	require.NoError(t, err)

	checkEvidenceJobs(t, repo, old, both, otherKind)
	checkEvidenceJobs(t, repo, current, portJob, timingJob, sightingJob, both)
	checkEvidenceJobs(t, repo, neighbor, portJob, timingJob, sightingJob, both, otherKind)
}

func checkEvidenceJobs(t *testing.T, repo *HostRepository, host uuid.UUID, want ...uuid.UUID) {
	t.Helper()
	page, total, err := repo.GetHostScans(t.Context(), host, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(len(want)), total)
	require.NotNil(t, page)
	ids := make([]uuid.UUID, 0, len(page))
	for _, scan := range page {
		ids = append(ids, scan.ID)
	}
	assert.ElementsMatch(t, want, ids)
}

// Do not guess when the recorded intervals leave a gap, overlap, or give
// no starting date. A directly linked result still identifies a host.
func TestHostScanAmbiguousOwnership(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	repo := NewHostRepository(database)
	occupant := func(start, end any) uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, `INSERT INTO hosts(ip_address,first_seen,retired_at)
			VALUES ($1,$2,$3) RETURNING id`, currentAddrIP, start, end)
	}
	first := occupant(nil, "2025-01-10")
	second := occupant("2025-01-20", "2025-01-30")
	third := occupant("2025-01-25", nil)
	for _, day := range []string{"2025-01-05", "2025-01-15", "2025-01-26"} {
		inventoryExec(t, database, `INSERT INTO scan_jobs(status, created_at, execution_details)
			VALUES ('pending', $1, '{"scan_targets":["192.0.2.84"]}') RETURNING id`, day)
	}
	direct := inventoryExec(t, database, `INSERT INTO scan_jobs(status,created_at)
		VALUES ('pending','2025-01-05') RETURNING id`)
	inventoryPort(t, database, direct, first, 80)
	checkEvidenceJobs(t, repo, first, direct)
	checkEvidenceJobs(t, repo, second)
	checkEvidenceJobs(t, repo, third)

	_, _, err = repo.GetHostScans(ctx, uuid.New(), 0, 10)
	require.True(t, errors.IsNotFound(err), "missing host: %v", err)
}
