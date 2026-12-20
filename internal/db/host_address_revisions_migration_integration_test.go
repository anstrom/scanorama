//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostAddressRevisionsMigration(t *testing.T) {
	ctx := t.Context()
	const migration = "069_host_address_revisions.sql"
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	owner := inventoryExec(t, database, `INSERT INTO hosts(ip_address, mac_address)
		VALUES ($1, '02:00:00:00:00:01') RETURNING id`, macConflictIP)
	// Seed the key and evidence exactly as the pre-upgrade writer did.
	c := newAddressCandidate(owner, "mac:v1/02:00:00:00:00:01/02:00:00:00:00:02")
	c.incumbentDevice = nil
	id, err := c.insert(ctx, database)
	require.NoError(t, err)
	require.NoError(t, newCandidateObservation(owner, id, uuid.New(), "enrichment").insert(ctx, database))
	before := hostHistorySnapshot(ctx, t, database, owner)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, owner))
	checkRevision := func(expected int) {
		t.Helper()
		var revision int
		require.NoError(t, database.GetContext(ctx, &revision,
			"SELECT COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=$1), 0)", owner))
		require.Equal(t, expected, revision)
	}
	checkRevision(0)
	applyMigrationsAfter(ctx, t, database, migrator, migration)
	f := &macConflictFixture{ctx: ctx, database: database, repo: NewHostRepository(database), host: owner}
	report := f.report("02:00:00:00:00:02")
	same, err := f.repo.RecordMACConflict(ctx, report)
	require.NoError(t, err)
	assert.Equal(t, id, same)
	first := f.pending(t, 0, 1, 1)[0]
	assert.Equal(t, int64(2), first.ReportCount)
	require.NotEmpty(t, first.EvidenceVersion)

	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	exec("UPDATE hosts SET device_id=$2, mac_address=NULL WHERE id=$1", owner, device)
	checkRevision(1)
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	checkRevision(1)
	// ON DELETE SET NULL must also invalidate the old link.
	exec("DELETE FROM devices WHERE id=$1", device)
	checkRevision(2)
	exec("UPDATE hosts SET mac_address='02:00:00:00:00:01' WHERE id=$1", owner)
	checkRevision(3)
	stale := f.pending(t, 0, 1, 1)[0]
	assert.True(t, stale.IncumbentChanged)
	assert.Empty(t, stale.EvidenceVersion)
	fresh, err := f.repo.RecordMACConflict(ctx, f.report(report.MAC))
	require.NoError(t, err)
	assert.NotEqual(t, id, fresh)
	var revisions []int
	require.NoError(t, database.SelectContext(ctx, &revisions,
		"SELECT incumbent_revision FROM host_address_candidates WHERE host_id=$1 ORDER BY incumbent_revision", owner))
	assert.Equal(t, []int{0, 3}, revisions)

	exec("UPDATE hosts SET ip_address=$2 WHERE id=$1", owner, macConflictOtherIP)
	checkRevision(4)
	exec("UPDATE hosts SET retired_at=now() WHERE id=$1", owner)
	checkRevision(5)
	_, err = database.ExecContext(ctx, "UPDATE host_address_revisions SET revision=0")
	requireCandidateError(t, err, pqerror.CheckViolation, "invalid revision")
	_, err = database.ExecContext(ctx, "UPDATE host_address_candidates SET incumbent_revision=-1")
	requireCandidateError(t, err, pqerror.CheckViolation, "negative candidate revision")
	exec("DELETE FROM hosts WHERE id=$1", owner)
	checkRevision(0)
	assertCandidateRows(t, database, 0, 0)
}
