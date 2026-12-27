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
)

// A job saved as remote reads back as remote, its final save keeps it so, and
// a job the server creates is not remote.
func TestDiscoveryJob_Remote(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)

	local, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{Networks: []string{"10.50.0.0/24"}})
	require.NoError(t, err)
	assert.False(t, local.Remote)

	_, ipnet, err := net.ParseCIDR("10.50.1.0/24")
	require.NoError(t, err)
	now := time.Now().UTC()
	remote := &DiscoveryJob{
		ID: uuid.New(), Network: NetworkAddr{IPNet: *ipnet}, Method: DiscoveryMethodARP,
		Status: DiscoveryJobStatusRunning, CreatedAt: now, Remote: true,
	}
	require.NoError(t, repo.SaveDiscoveryJob(ctx, remote))
	remote.Status = DiscoveryJobStatusCompleted
	remote.CompletedAt = &now
	require.NoError(t, repo.SaveDiscoveryJob(ctx, remote))

	got, err := repo.GetDiscoveryJob(ctx, remote.ID)
	require.NoError(t, err)
	assert.True(t, got.Remote)
	assert.Equal(t, DiscoveryJobStatusCompleted, got.Status)

	jobs, _, err := repo.ListDiscoveryJobs(ctx, DiscoveryFilters{}, 0, 10)
	require.NoError(t, err)
	byID := map[uuid.UUID]bool{}
	for _, j := range jobs {
		byID[j.ID] = j.Remote
	}
	assert.False(t, byID[local.ID])
	assert.True(t, byID[remote.ID])
}
