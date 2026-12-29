//go:build integration

package db

import (
	"context"
	stderrors "errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// concurrentStarts is how many requests race to start discovery on one network.
const concurrentStarts = 8

// newDiscoveryScratchDB returns a scratch database with migrations applied up
// to, not including, name ("" applies them all), and a pool large enough for
// concurrent transactions.
func newDiscoveryScratchDB(ctx context.Context, t *testing.T, name string) (*DB, *historyMigrator) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	cfg := testDBConfig()
	cfg.MaxOpenConns = concurrentStarts + 2
	cfg.MaxIdleConns = concurrentStarts + 2
	database, cleanup, err := setupCleanMigrationDatabase(ctx, cfg, t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	if name == "" {
		name = "~" // sorts after every numbered migration
	}
	return database, applyMigrationsBefore(ctx, t, database, name)
}

func insertDiscoveryTestNetwork(ctx context.Context, t *testing.T, database *DB, name, cidr string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, discovery_method, is_active, scan_enabled)
		VALUES ($1, $2, $3, 'ping', true, true)`, id, name, cidr)
	require.NoError(t, err)
	return id
}

// TestStartDiscoveryJob_OneRunningPerNetwork races concurrent starts of
// pending jobs on one network: exactly one may run, the rest get a conflict
// wrapping ErrDiscoveryAlreadyRunning and stay pending (#1307).
func TestStartDiscoveryJob_OneRunningPerNetwork(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)

	networkID := insertDiscoveryTestNetwork(ctx, t, database, "one-running", "10.46.0.0/24")
	jobs := make([]uuid.UUID, concurrentStarts)
	for i := range jobs {
		job, err := repo.CreateDiscoveryJob(ctx, CreateDiscoveryJobInput{
			Networks: []string{"10.46.0.0/24"}, Method: "ping", NetworkID: &networkID,
		})
		require.NoError(t, err)
		jobs[i] = job.ID
	}

	errs := make([]error, len(jobs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, id := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = repo.StartDiscoveryJob(ctx, id)
		}()
	}
	close(start)
	wg.Wait()

	var winner uuid.UUID
	for i, err := range errs {
		if err == nil {
			assert.Equal(t, uuid.Nil, winner, "only one start may succeed")
			winner = jobs[i]
			continue
		}
		assert.ErrorIs(t, err, ErrDiscoveryAlreadyRunning)
		assert.True(t, errors.IsConflict(err), "a refused start is a conflict: %v", err)
	}
	require.NotEqual(t, uuid.Nil, winner, "one start must succeed")

	var running, pending int
	require.NoError(t, database.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'running'), COUNT(*) FILTER (WHERE status = 'pending')
		FROM discovery_jobs WHERE network_id = $1`, networkID).Scan(&running, &pending))
	assert.Equal(t, 1, running)
	assert.Equal(t, concurrentStarts-1, pending, "refused jobs stay pending")

	// Once the running job ends, another may start.
	require.NoError(t, repo.StopDiscoveryJob(ctx, winner, "stopped by user"))
	next := jobs[0]
	if next == winner {
		next = jobs[1]
	}
	require.NoError(t, repo.StartDiscoveryJob(ctx, next))
}

// TestSaveDiscoveryJob_OneRunningPerNetwork covers the engine's path, which
// inserts its job as running: a scheduled run is refused while the network
// has a running job, other networks and ad-hoc jobs are not limited.
func TestSaveDiscoveryJob_OneRunningPerNetwork(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDiscoveryRepository(database)

	networkID := insertDiscoveryTestNetwork(ctx, t, database, "engine-a", "10.46.1.0/24")
	otherID := insertDiscoveryTestNetwork(ctx, t, database, "engine-b", "10.46.2.0/24")

	running := func(network string, id *uuid.UUID) *DiscoveryJob {
		_, ipnet, err := net.ParseCIDR(network)
		require.NoError(t, err)
		return &DiscoveryJob{
			ID: uuid.New(), NetworkID: id, Network: NetworkAddr{IPNet: *ipnet}, Method: "ping",
			Status: DiscoveryJobStatusRunning, CreatedAt: time.Now(),
		}
	}

	first := running("10.46.1.0/24", &networkID)
	require.NoError(t, repo.SaveDiscoveryJob(ctx, first))

	err := repo.SaveDiscoveryJob(ctx, running("10.46.1.0/24", &networkID))
	require.Error(t, err)
	assert.True(t, stderrors.Is(err, ErrDiscoveryAlreadyRunning), "got %v", err)

	require.NoError(t, repo.SaveDiscoveryJob(ctx, running("10.46.2.0/24", &otherID)),
		"another network is not limited")
	require.NoError(t, repo.SaveDiscoveryJob(ctx, running("10.46.9.0/24", nil)),
		"an ad-hoc job of a CIDR that is no saved network is not limited")
	require.NoError(t, repo.SaveDiscoveryJob(ctx, running("10.46.9.0/24", nil)),
		"nor is a second ad-hoc job")
	// An ad-hoc job of the network's own CIDR is linked to it, so it is
	// that network's discovery and is limited like one.
	err = repo.SaveDiscoveryJob(ctx, running("10.46.1.0/24", nil))
	assert.True(t, stderrors.Is(err, ErrDiscoveryAlreadyRunning), "got %v", err)

	// Finishing the first job (the engine's upsert) frees the network.
	now := time.Now()
	first.Status = DiscoveryJobStatusCompleted
	first.CompletedAt = &now
	require.NoError(t, repo.SaveDiscoveryJob(ctx, first))
	require.NoError(t, repo.SaveDiscoveryJob(ctx, running("10.46.1.0/24", &networkID)))
}

// TestMigration046_OneRunningPerNetwork seeds networks that already have
// several running jobs, applies 046 and checks that only the newest running
// job per network is kept running.
func TestMigration046_OneRunningPerNetwork(t *testing.T) {
	ctx := context.Background()
	const migration046 = "046_discovery_one_running_per_network.sql"
	database, migrator := newDiscoveryScratchDB(ctx, t, migration046)

	dupID := insertDiscoveryTestNetwork(ctx, t, database, "dup", "10.46.3.0/24")
	singleID := insertDiscoveryTestNetwork(ctx, t, database, "single", "10.46.4.0/24")

	insert := func(networkID *uuid.UUID, status string, age time.Duration) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at)
			VALUES ($1, $2, '10.46.3.0/24', 'ping', $3, $4)`,
			id, networkID, status, time.Now().Add(-age))
		require.NoError(t, err)
		return id
	}
	oldest := insert(&dupID, "running", 3*time.Hour)
	older := insert(&dupID, "running", 2*time.Hour)
	newest := insert(&dupID, "running", time.Hour)
	completed := insert(&dupID, "completed", 4*time.Hour)
	single := insert(&singleID, "running", time.Hour)
	adHocA := insert(nil, "running", 2*time.Hour)
	adHocB := insert(nil, "running", time.Hour)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration046))
	applyMigrationsAfter(ctx, t, database, migrator, migration046)

	repo := NewDiscoveryRepository(database)
	status := func(id uuid.UUID) (string, *string) {
		job, err := repo.GetDiscoveryJob(ctx, id)
		require.NoError(t, err)
		return job.Status, job.ErrorMessage
	}
	for _, id := range []uuid.UUID{oldest, older} {
		s, msg := status(id)
		assert.Equal(t, DiscoveryJobStatusFailed, s)
		require.NotNil(t, msg)
		assert.Equal(t, "superseded by a newer discovery job on the same network", *msg)
	}
	for _, id := range []uuid.UUID{newest, single, adHocA, adHocB} {
		s, msg := status(id)
		assert.Equal(t, DiscoveryJobStatusRunning, s)
		assert.Nil(t, msg)
	}
	s, _ := status(completed)
	assert.Equal(t, DiscoveryJobStatusCompleted, s)

	// The index is in place: a second running job on dup is refused.
	pending := insert(&dupID, "pending", 0)
	assert.ErrorIs(t, repo.StartDiscoveryJob(ctx, pending), ErrDiscoveryAlreadyRunning)
}
