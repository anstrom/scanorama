//go:build integration

package discovery

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// startedAtTestNetwork returns a /29 in the benchmarking range and one address
// in it, and removes the network's hosts and jobs when the test ends.
func startedAtTestNetwork(t *testing.T, database *db.DB) (cidr, host string) {
	t.Helper()
	second, third, block := 18+rand.IntN(2), rand.IntN(256), rand.IntN(32)*8 //nolint:gosec // test data
	cidr = fmt.Sprintf("198.%d.%d.%d/29", second, third, block)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = database.ExecContext(ctx, `DELETE FROM discovery_jobs WHERE network = $1::cidr`, cidr)
		_, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address <<= $1::cidr`, cidr)
	})
	return cidr, fmt.Sprintf("198.%d.%d.%d", second, third, block+1)
}

// storedDiscoveryJob reads the job as the API does.
func storedDiscoveryJob(t *testing.T, database *db.DB, id uuid.UUID) *db.DiscoveryJob {
	t.Helper()
	job, err := db.NewDiscoveryRepository(database).GetDiscoveryJob(context.Background(), id)
	require.NoError(t, err)
	return job
}

// assertStartedBetween checks that job has a start time inside [before, after]
// and not after its completion. The database keeps microseconds.
func assertStartedBetween(t *testing.T, job *db.DiscoveryJob, before, after time.Time) {
	t.Helper()
	require.NotNil(t, job.StartedAt, "a job that ran has a start time")
	require.NotNil(t, job.CompletedAt)
	assert.WithinRange(t, *job.StartedAt, before.Truncate(time.Microsecond), after.Add(time.Microsecond))
	assert.False(t, job.StartedAt.After(*job.CompletedAt),
		"started_at %s is after completed_at %s", job.StartedAt, job.CompletedAt)
}

// A discovery run by Discover, which scheduled discoveries use, records when
// it started, whether it completes or fails (#1658).
func TestDiscover_RecordsStartedAt_Integration(t *testing.T) {
	database := connectIntegrationDB(t)

	for _, tc := range []struct {
		name   string
		nmap   func(t *testing.T, host string)
		status string
	}{
		{"completed", oneHostUpNmap, db.DiscoveryJobStatusCompleted},
		{"failed", func(t *testing.T, _ string) { writeFakeNmap(t, "exit 1") }, db.DiscoveryJobStatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cidr, host := startedAtTestNetwork(t, database)
			tc.nmap(t, host)
			engine := NewEngine(database)
			engine.rawSockets = rawSockets(true)
			obs := newRecordingObserver()
			engine.SetJobObserver(obs)

			before := time.Now()
			job, err := engine.Discover(context.Background(), &Config{Network: cidr, Method: methodPing})
			require.NoError(t, err)
			obs.waitFinished(t)
			after := time.Now()

			stored := storedDiscoveryJob(t, database, job.ID)
			assert.Equal(t, tc.status, stored.Status)
			assertStartedBetween(t, stored, before, after)
		})
	}
}

// A discovery started through the API is claimed as running and then waits for
// a scan queue worker. Its start time is when ScanNetwork begins the run, and
// a job that is stopped before that has none (#1658).
func TestScanNetwork_RecordsStartedAtWhenTheRunBegins_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	repo := db.NewDiscoveryRepository(database)

	claimJob := func(t *testing.T) (job *db.DiscoveryJob, engine *Engine, host string) {
		t.Helper()
		cidr, host := startedAtTestNetwork(t, database)
		job, err := repo.CreateDiscoveryJob(ctx, db.CreateDiscoveryJobInput{
			Networks: []string{cidr}, Method: methodPing,
		})
		require.NoError(t, err)
		require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))
		engine = NewEngine(database)
		engine.rawSockets = rawSockets(true)
		return job, engine, host
	}

	t.Run("run", func(t *testing.T) {
		job, engine, host := claimJob(t)
		oneHostUpNmap(t, host)
		assert.Nil(t, storedDiscoveryJob(t, database, job.ID).StartedAt,
			"a job waiting for a worker has not started")

		before := time.Now()
		_, err := engine.ScanNetwork(ctx, &Config{Network: job.Network.String(), Method: methodPing}, job.ID)
		require.NoError(t, err)
		status, completedAt := db.DiscoveryJobStatusCompleted, time.Now()
		_, err = repo.UpdateDiscoveryJob(ctx, job.ID,
			db.UpdateDiscoveryJobInput{Status: &status, CompletedAt: &completedAt})
		require.NoError(t, err)

		assertStartedBetween(t, storedDiscoveryJob(t, database, job.ID), before, completedAt)
	})

	t.Run("stopped while waiting", func(t *testing.T) {
		job, engine, host := claimJob(t)
		argsFile := argRecordingNmapUp(t, host)
		require.NoError(t, repo.StopDiscoveryJob(ctx, job.ID, db.DiscoveryStoppedByUser))
		stopped := storedDiscoveryJob(t, database, job.ID)

		// The queue still hands the job to a worker.
		_, err := engine.ScanNetwork(ctx, &Config{Network: job.Network.String(), Method: methodPing}, job.ID)

		assert.ErrorIs(t, err, ErrJobNotRunning)
		assert.NoFileExists(t, argsFile, "a stopped job is not probed")
		assert.Equal(t, stopped, storedDiscoveryJob(t, database, job.ID))
		assert.Nil(t, stopped.StartedAt)
	})
}

// actOnStart acts on a job between Discover saving it and its run beginning.
type actOnStart struct {
	*recordingObserver
	act func(id uuid.UUID)
}

func (o actOnStart) DiscoveryStarted(job *db.DiscoveryJob) { o.act(job.ID) }

// A scheduled discovery that is stopped or deleted before its run begins
// probes nothing, and its final save neither completes nor restores the job.
func TestDiscover_JobEndedBeforeItRuns_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	repo := db.NewDiscoveryRepository(database)

	for _, tc := range []struct {
		name string
		end  func(id uuid.UUID) error
	}{
		{"stopped", func(id uuid.UUID) error {
			return repo.StopDiscoveryJob(ctx, id, db.DiscoveryStoppedByUser)
		}},
		{"deleted", func(id uuid.UUID) error { return repo.DeleteDiscoveryJob(ctx, id) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cidr, host := startedAtTestNetwork(t, database)
			argsFile := argRecordingNmapUp(t, host)
			engine := NewEngine(database)
			engine.rawSockets = rawSockets(true)
			var ended *db.DiscoveryJob
			obs := newRecordingObserver()
			engine.SetJobObserver(actOnStart{obs, func(id uuid.UUID) {
				require.NoError(t, tc.end(id))
				ended, _ = repo.GetDiscoveryJob(ctx, id) // nil once deleted
			}})

			job, err := engine.Discover(ctx, &Config{Network: cidr, Method: methodPing})
			require.NoError(t, err)
			call := obs.waitFinished(t)

			assert.ErrorIs(t, call.err, ErrJobNotRunning)
			assert.NoFileExists(t, argsFile)
			after, _ := repo.GetDiscoveryJob(ctx, job.ID)
			assert.Equal(t, ended, after)
		})
	}
}
