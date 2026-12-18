//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// TestCreateDiscoveryJob_LinksSavedNetworkByCIDR covers #1377: a job created
// without a network_id for a saved network's exact CIDR is linked to it, so
// finishing the run stamps the network's last discovery. A CIDR that is not a
// saved network, or only overlaps one, stays unlinked.
func TestCreateDiscoveryJob_LinksSavedNetworkByCIDR(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)
	networkID := insertDiscoveryTestNetwork(ctx, t, database, "linked", "10.47.0.0/24")

	job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
		Networks: []string{"10.47.0.0/24"}, Method: "ping",
	})
	require.NoError(t, err)
	require.NotNil(t, job.NetworkID, "job for a saved network's CIDR must be linked")
	assert.Equal(t, networkID, *job.NetworkID)

	for _, cidr := range []string{"10.47.0.0/25", "10.48.0.0/24"} {
		other, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
			Networks: []string{cidr}, Method: "ping",
		})
		require.NoError(t, err)
		assert.Nil(t, other.NetworkID, "%s is not a saved network", cidr)
	}

	_, err = repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
		Networks: []string{"10.48.0.0/24"}, Method: "ping", NetworkID: &networkID,
	})
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "a network_id with another CIDR is refused: %v", err)
	missing := uuid.New()
	_, err = repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
		Networks: []string{"10.47.0.0/24"}, Method: "ping", NetworkID: &missing,
	})
	assert.True(t, errors.IsNotFound(err), "a network_id naming no network is not found: %v", err)

	require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))
	completed := DiscoveryJobStatusCompleted
	now := time.Now().UTC()
	_, err = repo.UpdateDiscoveryJob(ctx, job.ID, UpdateDiscoveryJobInput{Status: &completed, CompletedAt: &now})
	require.NoError(t, err)

	var lastDiscovery *time.Time
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT last_discovery FROM networks WHERE id = $1`, networkID).Scan(&lastDiscovery))
	assert.NotNil(t, lastDiscovery, "a finished linked run stamps the network's last discovery")
}

// TestSaveDiscoveryJob_LinksSavedNetworkByCIDR: a job the discovery engine
// inserts without a network_id (an ad-hoc run of a CIDR) is linked to the
// saved network with that exact CIDR, so finishing it stamps the network's
// last discovery. A CIDR that only overlaps a saved network stays unlinked.
func TestSaveDiscoveryJob_LinksSavedNetworkByCIDR(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)
	networkID := insertDiscoveryTestNetwork(ctx, t, database, "engine-linked", "10.46.0.0/24")

	save := func(cidr string) *DiscoveryJob {
		_, ipnet, err := net.ParseCIDR(cidr)
		require.NoError(t, err)
		job := &DiscoveryJob{
			ID: uuid.New(), Network: NetworkAddr{IPNet: *ipnet}, Method: DiscoveryMethodPing,
			Status: DiscoveryJobStatusRunning, CreatedAt: time.Now().UTC(),
		}
		require.NoError(t, repo.SaveDiscoveryJob(ctx, job))
		now := time.Now().UTC()
		job.Status = DiscoveryJobStatusCompleted
		job.CompletedAt = &now
		require.NoError(t, repo.SaveDiscoveryJob(ctx, job))
		return job
	}

	linked := save("10.46.0.0/24")
	got, err := repo.GetDiscoveryJob(ctx, linked.ID)
	require.NoError(t, err)
	require.NotNil(t, got.NetworkID, "an engine job for a saved network's CIDR must be linked")
	assert.Equal(t, networkID, *got.NetworkID)

	var lastDiscovery *time.Time
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT last_discovery FROM networks WHERE id = $1`, networkID).Scan(&lastDiscovery))
	assert.NotNil(t, lastDiscovery, "a finished linked run stamps the network's last discovery")

	other := save("10.46.0.0/25")
	got, err = repo.GetDiscoveryJob(ctx, other.ID)
	require.NoError(t, err)
	assert.Nil(t, got.NetworkID, "a CIDR that only overlaps a saved network stays unlinked")
}
