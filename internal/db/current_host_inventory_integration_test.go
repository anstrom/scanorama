//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurrentHostInventory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	retired := seedRetiredHost(ctx, t, database)
	repo := NewHostRepository(database)
	job, current := uuid.New(), uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs(id,status,started_at,completed_at)
		VALUES ($1,'completed',now(),now())`, job)
	require.NoError(t, err)
	jobs := NewScanJobRepository(database)
	require.NoError(t, jobs.RecordHostTiming(ctx, job, retired, 12000, 100))

	// Both records have the same IP. Only the retired one has a device and is up.
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts(id, ip_address, status, tags)
		VALUES ($1, $2, 'down', '{studio}')`, current, currentAddrIP)
	require.NoError(t, err)

	for _, filter := range []*HostFilters{{}, {Search: currentAddrIP}, {Network: currentAddrNetwork}} {
		page, total, err := repo.ListHosts(ctx, filter, 0, 1)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, page, 1)
		assert.Equal(t, current, page[0].ID)
		ids, err := repo.ListHostIDs(ctx, filter, 0)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{current}, ids)
	}
	page, total, err := repo.ListHosts(ctx, &HostFilters{Status: HostStatusUp}, 0, 1)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, page)

	tags, err := repo.GetAllTags(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"studio"}, tags)

	// The retired record's timing must not mark the current one slow,
	// and its stale "up" status must not count as a batch exclusion.
	assertSlowEvidence(ctx, t, repo, []uuid.UUID{})
	assertSlowExclusions(ctx, t, repo, 0)
	require.NoError(t, jobs.RecordHostTiming(ctx, job, current, 12000, 100))
	tags, err = repo.GetAllTags(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"slow-scan", "studio"}, tags)
	assertSlowEvidence(ctx, t, repo, []uuid.UUID{current})
	assertSlowExclusions(ctx, t, repo, 0)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET status = 'up' WHERE id = $1", current)
	require.NoError(t, err)
	assertSlowExclusions(ctx, t, repo, 1)

	historical, err := repo.GetHost(ctx, retired)
	require.NoError(t, err)
	assert.Equal(t, retired, historical.ID)
	assert.Contains(t, historical.Tags, "office")
}

// assertSlowEvidence checks that slow-target lookups at the shared address
// see only current records with their own timing, each exactly once.
func assertSlowEvidence(ctx context.Context, t *testing.T, repo *HostRepository, want []uuid.UUID) {
	t.Helper()
	wantIPs := make([]string, 0, len(want))
	for range want {
		wantIPs = append(wantIPs, currentAddrIP)
	}
	for _, target := range []string{currentAddrIP, currentAddrNetwork} {
		ips, err := repo.SlowTargetIPs(ctx, []string{target})
		require.NoError(t, err)
		assert.Equal(t, wantIPs, ips, "SlowTargetIPs(%s)", target)

		page, total, err := repo.ListHosts(ctx, &HostFilters{SlowTargets: []string{target}}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(len(want)), total, "ListHosts(SlowTargets=%s) total", target)
		ids := make([]uuid.UUID, 0, len(page))
		for _, h := range page {
			ids = append(ids, h.ID)
		}
		assert.Equal(t, want, ids, "ListHosts(SlowTargets=%s)", target)
	}
}

func assertSlowExclusions(ctx context.Context, t *testing.T, repo *HostRepository, want int) {
	t.Helper()
	count, err := repo.CountBatchExclusions(ctx, HostFilters{ExcludeSlow: true, Network: currentAddrNetwork}, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, want, count, "CountBatchExclusions(ExcludeSlow)")
}
