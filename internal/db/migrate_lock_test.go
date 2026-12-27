//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigratorUp_ConcurrentCallsSucceed starts several migrators, each with its
// own connection pool (as separate processes would have), against one empty
// database at the same moment. Without serialization they race on
// CREATE TABLE schema_migrations and on individual migrations.
func TestMigratorUp_ConcurrentCallsSucceed(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping migration test in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cleanDB, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	t.Cleanup(cleanup)

	var dbName string
	require.NoError(t, cleanDB.GetContext(ctx, &dbName, "SELECT current_database()"))
	cfg := configs[0]
	cfg.Database = dbName

	const workers = 4
	pools := make([]*DB, workers)
	for i := range pools {
		pools[i], err = Connect(ctx, &cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = pools[i].Close() })
	}

	start := make(chan struct{})
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			errs[i] = NewMigrator(pools[i].DB).Up(ctx)
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "migrator %d", i)
	}

	files, err := NewMigrator(cleanDB.DB).getMigrationFiles()
	require.NoError(t, err)
	var applied int
	require.NoError(t, cleanDB.GetContext(ctx, &applied, "SELECT COUNT(*) FROM schema_migrations"))
	assert.Equal(t, len(files), applied, "each migration must be recorded exactly once")

	// The lock must be released once Up returns. Session-level advisory locks
	// belong to one backend, so take and release it on a pinned connection.
	conn, err := cleanDB.Connx(ctx)
	require.NoError(t, err)
	defer conn.Close()
	var acquired bool
	require.NoError(t, conn.GetContext(ctx, &acquired, "SELECT pg_try_advisory_lock($1)", migrationLockKey))
	assert.True(t, acquired, "migration advisory lock still held after Up returned")
	_, err = conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey)
	require.NoError(t, err)
}

// TestMigratorUp_WaitsForLockAndHonorsContext checks that Up blocks while
// another session holds the migration lock, returns the context error if the
// caller gives up, and succeeds once the lock is released.
func TestMigratorUp_WaitsForLockAndHonorsContext(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping migration test in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	cleanDB, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()

	holder, err := cleanDB.Connx(ctx)
	require.NoError(t, err)
	defer holder.Close()
	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey)
	require.NoError(t, err)

	const waitTimeout = 300 * time.Millisecond
	waitCtx, waitCancel := context.WithTimeout(ctx, waitTimeout)
	defer waitCancel()
	err = NewMigrator(cleanDB.DB).Up(waitCtx)
	require.Error(t, err, "Up must not run while another session holds the lock")
	assert.Contains(t, err.Error(), "failed to acquire migration lock")

	var tableExists bool
	require.NoError(t, cleanDB.GetContext(ctx, &tableExists,
		"SELECT to_regclass('public.schema_migrations') IS NOT NULL"))
	assert.False(t, tableExists, "Up ran migrations without holding the lock")

	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey)
	require.NoError(t, err)

	require.NoError(t, NewMigrator(cleanDB.DB).Up(ctx))
}
