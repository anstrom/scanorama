//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The original occupant times out during a run ending at the handover.
// Its event must remain visible without subtracting a second unchanged host.
func TestDiscoveryOwnership(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)
	handover := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	before := handover.Add(-time.Hour)
	after := handover.Add(time.Hour)
	run := func(at time.Time) uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, `INSERT INTO discovery_jobs(network, method, status, created_at, completed_at)
			VALUES ($1, 'tcp', 'completed', $2, $3) RETURNING id`, currentAddrNetwork, at.Add(-time.Minute), at)
	}
	first, last, next := run(before), run(handover), run(after)
	host := func(ip string, seen time.Time, retired any) uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, `INSERT INTO hosts(ip_address, status, first_seen, retired_at)
			VALUES ($1, 'up', $2, $3) RETURNING id`, ip, seen, retired)
	}
	start := before.Add(-time.Hour)
	old := host(currentAddrIP, start, handover)
	current := host(currentAddrIP, handover, nil)
	host("192.0.2.85", start, nil)                // unchanged throughout
	host("192.0.2.86", start, handover)           // no successor
	host("192.0.2.87", after.Add(time.Hour), nil) // first seen after all three runs
	host("198.51.100.1", start, nil)              // outside the network
	inventoryExec(t, database, `INSERT INTO host_timeout_events(host_id, discovery_run_id, recorded_at)
		VALUES ($1, $2, $3) RETURNING id`, old, last, handover.Add(-time.Second))

	for _, tc := range []struct {
		job              uuid.UUID
		atEnd, unchanged int
	}{{first, 3, 3}, {last, 2, 2}, {next, 2, 2}} {
		same, err := repo.CompareDiscoveryRuns(ctx, tc.job, tc.job)
		require.NoError(t, err)
		assert.Equal(t, tc.atEnd, same.UnchangedCount)
		diff, err := repo.GetDiscoveryDiff(ctx, tc.job)
		require.NoError(t, err)
		assert.Equal(t, tc.unchanged, diff.UnchangedCount)
		if tc.job == last {
			require.Len(t, diff.GoneHosts, 1)
			assert.Equal(t, old, diff.GoneHosts[0].ID)
			// The replacement is new between runs but this job did not create it.
			assert.Empty(t, diff.NewHosts)
		}
	}
	compared, err := repo.CompareDiscoveryRuns(ctx, first, last)
	require.NoError(t, err)
	assert.Equal(t, 1, compared.UnchangedCount)
	require.Len(t, compared.NewHosts, 1)
	assert.Equal(t, current, compared.NewHosts[0].ID)
	require.Len(t, compared.GoneHosts, 1)
	assert.Equal(t, old, compared.GoneHosts[0].ID)
}

// An open run has no completion timestamp. A host present in both lists
// still accounts for only one of the two known occupants.
func TestDiscoveryUnchangedDuringOpenRun(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)
	job := inventoryExec(t, database, `INSERT INTO discovery_jobs(network, method, status)
		VALUES ($1, 'tcp', 'running') RETURNING id`, currentAddrNetwork)
	_, err := database.ExecContext(ctx, `INSERT INTO hosts(ip_address, first_seen, retired_at) VALUES
		('192.0.2.11', NOW() - interval '1 day', NULL),
		('192.0.2.12', NOW() - interval '1 day', NOW() - interval '1 hour'),
		('192.0.2.13', NULL, NULL)`)
	require.NoError(t, err)
	id := inventoryExec(t, database, "INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", currentAddrIP)
	_, err = database.ExecContext(ctx, `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
		 observed_at, created_host)
		VALUES ($1,$2,'discovery',$3,`+serverObserverSQL+`,now(),true)`, id, currentAddrIP, job)
	require.NoError(t, err)
	inventoryExec(t, database, `INSERT INTO host_timeout_events(host_id, discovery_run_id)
		VALUES ($1, $2) RETURNING id`, id, job)

	diff, err := repo.GetDiscoveryDiff(ctx, job)
	require.NoError(t, err)
	require.Len(t, diff.NewHosts, 1)
	require.Len(t, diff.GoneHosts, 1)
	assert.Equal(t, id, diff.NewHosts[0].ID)
	assert.Equal(t, id, diff.GoneHosts[0].ID)
	assert.Equal(t, 1, diff.UnchangedCount)
}
