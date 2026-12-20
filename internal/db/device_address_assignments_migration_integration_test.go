//go:build integration

package db

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceAddressAssignmentsUpgrade(t *testing.T) {
	const migration = "074_device_address_assignments.sql"
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	office := insertDiscoveryTestNetwork(ctx, t, database, "Office", "192.0.2.0/24")
	lab := insertDiscoveryTestNetwork(ctx, t, database, "Lab", "192.0.2.0/26")
	insertDiscoveryTestNetwork(ctx, t, database, "Remote", "198.51.100.0/24")
	device := inventoryExec(t, database, "INSERT INTO devices (name) VALUES ('Laptop') RETURNING id")
	exec("INSERT INTO hosts (ip_address,device_id,retired_at) VALUES ('192.0.2.20',$1,now())", device)
	exec("INSERT INTO hosts (ip_address) VALUES ('192.0.2.21')")
	host := inventoryExec(t, database, `INSERT INTO hosts (ip_address,device_id,status,first_seen)
        VALUES ('192.0.2.20',$1,'down',now()-interval '1 year') RETURNING id`, device)
	exec(`INSERT INTO host_observations
        (host_id,observed_ip,observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
        VALUES ($1,'192.0.2.20','discovery',$2,`+serverObserverSQL+`,now())`, host, uuid.New())
	before := hostHistorySnapshot(ctx, t, database, host)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, host))

	snapshot := func() string {
		t.Helper()
		var value string
		require.NoError(t, database.GetContext(ctx, &value,
			"SELECT jsonb_agg(a)::text FROM device_address_assignments a"))
		return value
	}
	original := snapshot()
	var match bool
	networks := fmt.Sprintf(`[{"id":"%s","cidr":"192.0.2.0/26","name":"Lab"},
        {"id":"%s","cidr":"192.0.2.0/24","name":"Office"}]`, lab, office)
	require.NoError(t, database.GetContext(ctx, &match, `SELECT count(*)=1 AND bool_and(
        host_id=$1 AND device_id=$2 AND ip_address='192.0.2.20' AND networks=$3::jsonb
        AND linked_at IS NULL AND recorded_at IS NOT NULL AND ended_at IS NULL AND end_reason IS NULL)
        FROM device_address_assignments`, host, device, networks))
	require.True(t, match, "only the current link is known: %s", original)

	exec("UPDATE networks SET name='Renamed' WHERE id=$1", office)
	exec("DELETE FROM networks WHERE id=$1", lab)
	exec("UPDATE hosts SET status='gone', mac_address='02:00:00:00:00:02', device_id=device_id WHERE id=$1", host)
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	assert.Equal(t, original, snapshot(), "network edits, a missing response and reapplying cannot rewrite the link")
	exec("UPDATE hosts SET device_id=NULL WHERE id=$1", host)
	require.NoError(t, database.GetContext(ctx, &match, `SELECT linked_at IS NULL AND ended_at IS NOT NULL
        AND end_reason='detached' AND networks=$1::jsonb FROM device_address_assignments`, networks))
	assert.True(t, match)
}

func TestDeviceAssignmentDirectChanges(t *testing.T) {
	f := newMACConflictFixture(t)
	next := inventoryExec(t, f.database, "INSERT INTO devices (name) VALUES ('New owner') RETURNING id")
	for _, q := range []string{
		"UPDATE hosts SET device_id=$2 WHERE id=$1",
		"UPDATE hosts SET ip_address='2001:db8::1' WHERE id=$1 AND device_id=$2",
		"DELETE FROM hosts WHERE id=$1 AND device_id=$2",
	} {
		result, err := f.database.ExecContext(f.ctx, q, f.host, next)
		require.NoError(t, err)
		n, err := result.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	rows := assignmentsOf(t, f, f.host)
	require.Len(t, rows, 3)
	assertClosed(t, rows[0], f.device, "reassigned")
	assertClosed(t, rows[1], next, "address_changed")
	assertClosed(t, rows[2], next, "host_deleted")
	assert.Equal(t, rows[0].EndedAt, rows[1].LinkedAt)
	assert.Equal(t, rows[1].EndedAt, rows[2].LinkedAt)
	assert.Equal(t, macConflictIP, rows[0].IPAddress)
	assert.Equal(t, macConflictIP, rows[1].IPAddress)
	assert.Equal(t, "2001:db8::1", rows[2].IPAddress)
	var networks string
	require.NoError(t, f.database.GetContext(f.ctx, &networks,
		"SELECT networks::text FROM device_address_assignments WHERE id=$1", rows[2].ID))
	assert.JSONEq(t, "[]", networks)
}

func TestDeviceAssignmentConstraints(t *testing.T) {
	f := newMACConflictFixture(t)
	const insert = `INSERT INTO device_address_assignments (host_id, device_id,ip_address,networks)
        VALUES ($1,$2,$3,'[]')`
	_, err := f.database.ExecContext(f.ctx, insert, f.host, uuid.New(), "192.0.2.10")
	requireCandidateError(t, err, pqerror.UniqueViolation, "two current assignments for a host")
	_, err = f.database.ExecContext(f.ctx, insert, uuid.New(), uuid.New(), macConflictIP)
	requireCandidateError(t, err, pqerror.UniqueViolation, "two current assignments at an address")
	for _, change := range []string{
		"ended_at=clock_timestamp()",
		"end_reason='detached'",
		"end_reason='timeout', ended_at=clock_timestamp()",
		"end_reason='detached', ended_at=linked_at-interval '1 day'",
		"networks='{}'",
	} {
		_, err = f.database.ExecContext(f.ctx,
			"UPDATE device_address_assignments SET "+change+" WHERE host_id=$1", f.host)
		requireCandidateError(t, err, pqerror.CheckViolation, change)
	}
}
