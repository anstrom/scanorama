//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHostLastTimeoutMigration pins migration 080 (#1768): a gone host keeps
// its count of misses after the upgrade, and a host that a scan has seen since
// its last miss starts over.
func TestHostLastTimeoutMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, (&Migrator{db: database.DB}).Up(ctx))
	_, err = database.ExecContext(ctx, `ALTER TABLE hosts DROP COLUMN last_timeout_at`)
	require.NoError(t, err)

	insert := func(ip, status, lastSeen string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO hosts (id, ip_address, status, timeout_count, last_seen)
			VALUES ($1, $2, $3, 5, NOW() - $4::interval)`, id, ip, status, lastSeen)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `
			INSERT INTO host_timeout_events (host_id, recorded_at)
			VALUES ($1, NOW() - INTERVAL '3 hours'), ($1, NOW() - INTERVAL '2 hours')`, id)
		require.NoError(t, err)
		return id
	}
	gone := insert("192.0.2.10", HostStatusGone, "1 day")
	revived := insert("192.0.2.11", HostStatusUp, "1 hour")

	migration, err := migrationFiles.ReadFile("080_host_last_timeout.sql")
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	runID := newDiscoveryRun(ctx, t, database)
	n, err := NewHostRepository(database).MarkGoneHosts(ctx, "192.0.2.0/24", nil, nil, runID, 3)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "only the host that was gone already is gone")

	requireHost := func(id uuid.UUID, wantStatus string, wantMisses int) {
		t.Helper()
		var status string
		var misses int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT status, timeout_count FROM hosts WHERE id = $1`, id).Scan(&status, &misses))
		assert.Equal(t, wantStatus, status)
		assert.Equal(t, wantMisses, misses)
	}
	requireHost(gone, HostStatusGone, 6)
	requireHost(revived, HostStatusUp, 1)
}

func newDiscoveryRun(ctx context.Context, t *testing.T, database *DB) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO discovery_jobs (id, network, method) VALUES ($1, '192.0.2.0/24', 'ping')`, id)
	require.NoError(t, err)
	return id
}
