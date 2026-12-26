//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// TestStartDiscoveryJob_Status checks that a start tells a job that is not
// there from one that cannot be started in its current status.
func TestStartDiscoveryJob_Status(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDiscoveryRepository(database)

	newJob := func(t *testing.T) uuid.UUID {
		t.Helper()
		job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{Networks: []string{"192.0.2.64/29"}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteDiscoveryJob(context.Background(), job.ID) })
		return job.ID
	}

	t.Run("missing job is not found", func(t *testing.T) {
		err := repo.StartDiscoveryJob(ctx, uuid.New())

		require.Error(t, err)
		assert.True(t, errors.IsNotFound(err), "%v", err)
	})

	t.Run("pending job starts", func(t *testing.T) {
		id := newJob(t)

		require.NoError(t, repo.StartDiscoveryJob(ctx, id))

		job, err := repo.GetDiscoveryJob(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, DiscoveryJobStatusRunning, job.Status)
	})

	for _, status := range []string{DiscoveryJobStatusRunning, DiscoveryJobStatusCompleted, "failed"} {
		t.Run(status+" job is a conflict", func(t *testing.T) {
			id := newJob(t)
			_, err := repo.UpdateDiscoveryJob(ctx, id, UpdateDiscoveryJobInput{Status: &status})
			require.NoError(t, err)

			err = repo.StartDiscoveryJob(ctx, id)

			require.Error(t, err)
			assert.True(t, errors.IsConflict(err), "%v", err)
			assert.Contains(t, err.Error(), `"`+status+`"`)
		})
	}
}
