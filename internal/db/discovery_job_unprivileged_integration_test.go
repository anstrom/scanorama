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

// TestDiscoveryJob_Unprivileged covers #1376: both ways a discovery run ends
// (the API's UpdateDiscoveryJob, the engine's SaveDiscoveryJob) record that
// nmap ran without raw sockets, and every read returns it.
func TestDiscoveryJob_Unprivileged(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)

	job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{Networks: []string{"10.49.0.0/24"}})
	require.NoError(t, err)
	assert.False(t, job.Unprivileged, "a new job has not run")

	unprivileged := true
	_, err = repo.UpdateDiscoveryJob(ctx, job.ID, UpdateDiscoveryJobInput{Unprivileged: &unprivileged})
	require.NoError(t, err)
	got, err := repo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.True(t, got.Unprivileged)

	_, ipnet, err := net.ParseCIDR("10.49.1.0/24")
	require.NoError(t, err)
	now := time.Now().UTC()
	engineJob := &DiscoveryJob{
		ID: uuid.New(), Network: NetworkAddr{IPNet: *ipnet}, Method: DiscoveryMethodPing,
		Status: DiscoveryJobStatusRunning, CreatedAt: now,
	}
	require.NoError(t, repo.SaveDiscoveryJob(ctx, engineJob))
	engineJob.Status = DiscoveryJobStatusCompleted
	engineJob.CompletedAt = &now
	engineJob.Unprivileged = true
	require.NoError(t, repo.SaveDiscoveryJob(ctx, engineJob))

	jobs, _, err := repo.ListDiscoveryJobs(ctx, DiscoveryFilters{}, 0, 10)
	require.NoError(t, err)
	byID := map[uuid.UUID]bool{}
	for _, j := range jobs {
		byID[j.ID] = j.Unprivileged
	}
	assert.True(t, byID[job.ID])
	assert.True(t, byID[engineJob.ID])
}
