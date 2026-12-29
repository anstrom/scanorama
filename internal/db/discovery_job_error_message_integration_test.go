//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscoveryJobErrorMessage(t *testing.T) {
	ctx := t.Context()
	database := newMigratedDatabase(t)
	oldJob := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO discovery_jobs (id, network, method, status, completed_at)
		VALUES ($1, '10.45.0.0/24', 'ping', 'failed', NOW())`, oldJob)
	require.NoError(t, err)

	repo := NewDiscoveryRepository(database)
	old, err := repo.GetDiscoveryJob(ctx, oldJob)
	require.NoError(t, err)
	assert.Equal(t, DiscoveryJobStatusFailed, old.Status)
	assert.Nil(t, old.ErrorMessage, "a job can fail without a recorded reason")

	job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{Networks: []string{"10.45.1.0/24"}})
	require.NoError(t, err)
	assert.Nil(t, job.ErrorMessage)
	require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))
	const reason = "network size too large (/8), maximum allowed is /16"
	require.NoError(t, repo.StopDiscoveryJob(ctx, job.ID, reason))

	failed, err := repo.GetDiscoveryJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, DiscoveryJobStatusFailed, failed.Status)
	require.NotNil(t, failed.ErrorMessage)
	assert.Equal(t, reason, *failed.ErrorMessage)

	jobs, _, err := repo.ListDiscoveryJobs(ctx, DiscoveryFilters{Status: DiscoveryJobStatusFailed}, 0, 10)
	require.NoError(t, err)
	byID := make(map[uuid.UUID]*DiscoveryJob, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
	}
	require.Contains(t, byID, job.ID)
	require.NotNil(t, byID[job.ID].ErrorMessage)
	assert.Equal(t, reason, *byID[job.ID].ErrorMessage)
	require.Contains(t, byID, oldJob)
	assert.Nil(t, byID[oldJob].ErrorMessage)

	// An engine run (a scheduled discovery) that a user stops: the run's
	// final save must not turn the job back into completed or drop the reason.
	_, ipnet, err := net.ParseCIDR("10.45.2.0/24")
	require.NoError(t, err)
	engineJob := &DiscoveryJob{
		ID: uuid.New(), Network: NetworkAddr{IPNet: *ipnet}, Method: "ping",
		Status: DiscoveryJobStatusRunning, CreatedAt: time.Now(),
	}
	require.NoError(t, repo.SaveDiscoveryJob(ctx, engineJob))
	require.NoError(t, repo.StopDiscoveryJob(ctx, engineJob.ID, "stopped by user"))
	now := time.Now()
	engineJob.Status = DiscoveryJobStatusCompleted
	engineJob.CompletedAt = &now
	engineJob.HostsDiscovered = 3
	require.NoError(t, repo.SaveDiscoveryJob(ctx, engineJob))

	stopped, err := repo.GetDiscoveryJob(ctx, engineJob.ID)
	require.NoError(t, err)
	assert.Equal(t, DiscoveryJobStatusFailed, stopped.Status)
	require.NotNil(t, stopped.ErrorMessage)
	assert.Equal(t, "stopped by user", *stopped.ErrorMessage)
	assert.Zero(t, stopped.HostsDiscovered)
}
