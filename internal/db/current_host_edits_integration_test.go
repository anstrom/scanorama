//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// TestCurrentHostEdits checks that user edits and deletes reach only current
// hosts: a retired host's UUID is not found, and neither it, its history nor
// the address's current owner changes. The subtests share one scratch
// database and run in order; bulk delete runs last because it removes the
// current owner.
func TestCurrentHostEdits(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	// Let a successor share the retired host's address, only in this database.
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)

	retired := seedRetiredHost(ctx, t, database)
	retiredBefore := hostHistorySnapshot(ctx, t, database, retired)
	current := insertCurrentEditHost(t, database, currentAddrIP)
	hosts := NewHostRepository(database)

	t.Run("retired id is not found", func(t *testing.T) {
		testRetiredHostEditsNotFound(ctx, t, database, hosts, retired, current)
		assert.Equal(t, retiredBefore, hostHistorySnapshot(ctx, t, database, retired))
	})
	t.Run("bulk tags change only current", func(t *testing.T) {
		ids := []uuid.UUID{retired, current, uuid.New()}
		for _, op := range []struct {
			action string
			tags   []string
		}{{"set", []string{"a", "b"}}, {"add", []string{"c"}}, {"remove", []string{"a"}}} {
			n, err := hosts.BulkUpdateTags(ctx, ids, op.tags, op.action)
			require.NoError(t, err, op.action)
			assert.Equal(t, int64(1), n, "%s: only the current host counts", op.action)
		}
		assert.ElementsMatch(t, []string{"b", "c"}, hostTags(ctx, t, database, current))
		assert.Equal(t, retiredBefore, hostHistorySnapshot(ctx, t, database, retired))
	})
	t.Run("current host edits succeed", func(t *testing.T) {
		testCurrentHostEditsSucceed(ctx, t, database, hosts, current)
		assert.Equal(t, retiredBefore, hostHistorySnapshot(ctx, t, database, retired))
	})
	t.Run("bulk delete removes only current", func(t *testing.T) {
		n, err := hosts.BulkDeleteHosts(ctx, []uuid.UUID{retired, current, uuid.New()})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
		assert.False(t, hostRowExists(ctx, t, database, current))
		assert.Equal(t, retiredBefore, hostHistorySnapshot(ctx, t, database, retired),
			"the retired host's row and history must be kept")
	})
}

func testRetiredHostEditsNotFound(
	ctx context.Context, t *testing.T, database *DB, hosts *HostRepository, retired, current uuid.UUID,
) {
	t.Helper()
	status, hostname, notes, name := HostStatusDown, "moved.lan", "moved", "Renamed"
	tags := []string{"moved"}
	edits := []struct {
		name string
		run  func(id uuid.UUID) error
	}{
		{"UpdateHost status", func(id uuid.UUID) error {
			_, err := hosts.UpdateHost(ctx, id, UpdateHostInput{Status: &status})
			return err
		}},
		{"UpdateHost fields", func(id uuid.UUID) error {
			_, err := hosts.UpdateHost(ctx, id, UpdateHostInput{Hostname: &hostname, Notes: &notes, Tags: &tags})
			return err
		}},
		{"UpdateCustomName set", func(id uuid.UUID) error {
			_, err := hosts.UpdateCustomName(ctx, id, &name)
			return err
		}},
		{"UpdateCustomName clear", func(id uuid.UUID) error {
			_, err := hosts.UpdateCustomName(ctx, id, nil)
			return err
		}},
		{"UpdateHostTags", func(id uuid.UUID) error { return hosts.UpdateHostTags(ctx, id, tags) }},
		{"AddHostTags", func(id uuid.UUID) error { return hosts.AddHostTags(ctx, id, tags) }},
		{"RemoveHostTags", func(id uuid.UUID) error { return hosts.RemoveHostTags(ctx, id, []string{"office"}) }},
		{"DeleteHost", func(id uuid.UUID) error { return hosts.DeleteHost(ctx, id) }},
	}
	currentBefore := hostHistorySnapshot(ctx, t, database, current)
	for _, edit := range edits {
		before := hostHistorySnapshot(ctx, t, database, retired)
		err := edit.run(retired)
		assert.True(t, errors.IsNotFound(err), "%s: want not found, got %v", edit.name, err)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired), edit.name)
		assert.Equal(t, currentBefore, hostHistorySnapshot(ctx, t, database, current),
			"%s must not reach the address's current owner", edit.name)
	}
}

func testCurrentHostEditsSucceed(
	ctx context.Context, t *testing.T, database *DB, hosts *HostRepository, current uuid.UUID,
) {
	t.Helper()
	status, name := HostStatusDown, "Printer"
	updated, err := hosts.UpdateHost(ctx, current, UpdateHostInput{Status: &status})
	require.NoError(t, err)
	assert.Equal(t, HostStatusDown, updated.Status)

	renamed, err := hosts.UpdateCustomName(ctx, current, &name)
	require.NoError(t, err)
	require.NotNil(t, renamed.CustomName)
	assert.Equal(t, name, *renamed.CustomName)

	require.NoError(t, hosts.UpdateHostTags(ctx, current, []string{"x"}))
	require.NoError(t, hosts.AddHostTags(ctx, current, []string{"y"}))
	require.NoError(t, hosts.RemoveHostTags(ctx, current, []string{"x"}))
	assert.Equal(t, []string{"y"}, hostTags(ctx, t, database, current))

	other := insertCurrentEditHost(t, database, "192.0.2.85")
	require.NoError(t, hosts.DeleteHost(ctx, other))
	assert.False(t, hostRowExists(ctx, t, database, other))
}

func insertCurrentEditHost(t *testing.T, database *DB, ip string) uuid.UUID {
	t.Helper()
	return inventoryExec(t, database,
		"INSERT INTO hosts (ip_address, tags, status) VALUES ($1, '{lab}', 'up') RETURNING id", ip)
}

func hostTags(ctx context.Context, t *testing.T, database *DB, id uuid.UUID) []string {
	t.Helper()
	var tags pq.StringArray
	require.NoError(t, database.GetContext(ctx, &tags, "SELECT tags FROM hosts WHERE id = $1", id))
	return []string(tags)
}

func hostRowExists(ctx context.Context, t *testing.T, database *DB, id uuid.UUID) bool {
	t.Helper()
	var exists bool
	require.NoError(t, database.GetContext(ctx, &exists, "SELECT EXISTS (SELECT 1 FROM hosts WHERE id = $1)", id))
	return exists
}
