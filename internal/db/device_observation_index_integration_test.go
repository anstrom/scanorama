//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceObservationIndexUpgrade(t *testing.T) {
	const migration = "081_device_observation_history.sql"
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	f := seedLocalAssignmentEvidence(t, database)

	// A single scan can see two interfaces on the same device at the same instant.
	const scan = `INSERT INTO host_observations
        (host_id,observed_ip,device_id_at_observation,observation_kind,run_id,
         observer_kind,observer_id,observer_name,observed_at)
        SELECT id,ip_address,$1,'scan',$2,` + serverObserverSQL + `,now() FROM hosts`
	f.exec(t, scan, nil, uuid.New())
	f.exec(t, scan, f.device, uuid.New())
	other := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	f.exec(t, "UPDATE hosts SET device_id=$1", other)
	snapshot := func() string {
		t.Helper()
		var history string
		require.NoError(t, database.GetContext(ctx, &history, `SELECT
            jsonb_agg(o ORDER BY host_id,observation_kind,run_id)::text FROM host_observations o`))
		return history
	}
	before := snapshot()
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	f.exec(t, string(script))
	assert.JSONEq(t, before, snapshot(), "a later assignment cannot change a recorded or missing device ID")

	f.exec(t, scan, other, uuid.New())
	// ANALYZE reads the whole small fixture. Both discovery sightings and all
	// four attributed scan rows belong in the index, the two unassigned rows do not.
	f.exec(t, "ANALYZE host_observations")
	var entries int
	var definition string
	require.NoError(t, database.QueryRowContext(ctx, `SELECT reltuples::int, pg_get_indexdef(oid)
        FROM pg_class WHERE oid='idx_host_observations_device_history'::regclass`).Scan(&entries, &definition))
	assert.Equal(t, 6, entries)
	assert.Contains(t, definition,
		"(device_id_at_observation, observed_at DESC, run_id DESC, observation_kind, host_id)")
	assert.Contains(t, definition, "device_id_at_observation IS NOT NULL")
}
