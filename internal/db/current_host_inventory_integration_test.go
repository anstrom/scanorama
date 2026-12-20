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
	require.NoError(t, jobs.RecordHostTiming(ctx, job, current, 12000, 100))
	tags, err = repo.GetAllTags(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"slow-scan", "studio"}, tags)

	historical, err := repo.GetHost(ctx, retired)
	require.NoError(t, err)
	assert.Equal(t, retired, historical.ID)
	assert.Contains(t, historical.Tags, "office")
}
