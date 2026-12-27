//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// A run that finishes after its job was stopped must not overwrite the stop.
func TestUpdateDiscoveryJob_OnlyIfRunning(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)
	job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
		Networks: []string{"192.0.2.0/29"}, Method: DiscoveryMethodPing,
	})
	require.NoError(t, err)
	require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))

	hosts, completed := 2, DiscoveryJobStatusCompleted
	_, err = repo.UpdateDiscoveryJob(ctx, job.ID, UpdateDiscoveryJobInput{
		HostsDiscovered: &hosts, OnlyIfRunning: true,
	})
	require.NoError(t, err, "a running job is updated")

	require.NoError(t, repo.StopDiscoveryJob(ctx, job.ID, DiscoveryStoppedByUser))
	_, err = repo.UpdateDiscoveryJob(ctx, job.ID, UpdateDiscoveryJobInput{Status: &completed, OnlyIfRunning: true})
	assert.True(t, errors.IsNotFound(err), "a stopped job is not updated: %v", err)

	stored, err := repo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, DiscoveryJobStatusFailed, stored.Status)
}
