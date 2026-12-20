//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurrentNetworkCounts(t *testing.T) {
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
	repo := NewNetworkRepository(database)

	_, err = database.ExecContext(ctx, `INSERT INTO hosts (ip_address, status, retired_at) VALUES
		('2001:db8::1', 'up', now()), ('2001:db8::2', 'down', NULL), ('2001:db8::3', 'up', NULL)`)
	require.NoError(t, err)
	stats, err := repo.Stats(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, stats.TotalHosts)
	assert.Equal(t, 1, stats.ActiveHosts)

	const name = "IPv6 inventory"
	network, err := repo.InsertNetwork(ctx, name, "2001:db8::/64", "", "tcp", true, true)
	require.NoError(t, err)
	assert.Equal(t, 2, network.HostCount)
	assert.Equal(t, 1, network.ActiveHostCount)

	// The previous occupant is the only record in the narrower network.
	network, err = repo.UpdateNetwork(ctx, network.ID, name, "2001:db8::1/128", "", "tcp", true, true)
	require.NoError(t, err)
	assert.Zero(t, network.HostCount)
	assert.Zero(t, network.ActiveHostCount)

	// A down host still owns its address. A status change must update both
	// the exact-address network and the enclosing network.
	parent, err := repo.InsertNetwork(ctx, "Parent", "2001:db8::/64", "", "tcp", true, true)
	require.NoError(t, err)
	network, err = repo.UpdateNetwork(ctx, network.ID, name, "2001:db8::2/128", "", "tcp", true, true)
	require.NoError(t, err)
	assert.Equal(t, 1, network.HostCount)
	assert.Zero(t, network.ActiveHostCount)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET status = 'up' WHERE ip_address = '2001:db8::2'")
	require.NoError(t, err)
	assert.Equal(t, inventoryCounts{Total: 1, Active: 1}, inventoryNetworkCounts(t, database, network.ID))
	assert.Equal(t, inventoryCounts{Total: 2, Active: 2}, inventoryNetworkCounts(t, database, parent.ID))
}
