//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/require"
)

const observedMACMigration = "071_observed_mac.sql"

func TestObservedMACUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, observedMACMigration)
	host := inventoryExec(t, database, `INSERT INTO hosts(ip_address, mac_address)
		VALUES ('192.0.2.71', '02:00:00:00:00:01') RETURNING id`)
	const legacy = `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, '192.0.2.71', 'discovery', $2, 'server', $3, 'Office', NOW())`
	observer := uuid.New()
	_, err := database.ExecContext(ctx, legacy, host, uuid.New(), observer)
	require.NoError(t, err)
	before := observationSnapshot(t, database)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, observedMACMigration))
	require.Equal(t, before, observationSnapshot(t, database))

	// An older writer must still be able to omit the MAC after the upgrade.
	_, err = database.ExecContext(ctx, legacy, host, uuid.New(), observer)
	require.NoError(t, err)
	run := uuid.New()
	_, err = database.ExecContext(ctx, insertObservedMAC, host, run, "02-00-00-00-00-AB")
	require.NoError(t, err)

	// Neither the old host's current MAC nor a successor's MAC can establish
	// what an earlier observer saw. Reapplying the migration must preserve this.
	_, err = database.ExecContext(ctx, `UPDATE hosts SET mac_address='02:00:00:00:00:02',
		retired_at=now() WHERE id=$1`, host)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts(ip_address,mac_address)
		VALUES ('192.0.2.71', '02:00:00:00:00:03')`)
	require.NoError(t, err)
	script, err := migrationFiles.ReadFile(observedMACMigration)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(script))
	require.NoError(t, err)

	var unknown, reported int
	require.NoError(t, database.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE observation_kind='discovery' AND observed_mac IS NULL),
		count(*) FILTER (WHERE run_id=$2 AND observed_mac::text='02:00:00:00:00:ab')
		FROM host_observations WHERE host_id=$1`, host, run).Scan(&unknown, &reported))
	require.Equal(t, 2, unknown)
	require.Equal(t, 1, reported)
	_, err = database.ExecContext(ctx, insertObservedMAC, host, run, "02:00:00:00:00:04")
	require.NotNil(t, pq.As(err, pqerror.UniqueViolation), "a changed MAC cannot create a second run: %v", err)
}

func observationSnapshot(t *testing.T, database *DB) string {
	t.Helper()
	var row string
	require.NoError(t, database.GetContext(t.Context(), &row,
		"SELECT jsonb_agg(to_jsonb(o) - 'observed_mac' ORDER BY run_id)::text FROM host_observations o"))
	return row
}

const insertObservedMAC = `INSERT INTO host_observations
	(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
	 observed_at, observed_mac)
	VALUES ($1, '192.0.2.71', 'enrichment', $2, 'agent', gen_random_uuid(), 'Office', NOW(), $3)`

func TestObservedMACValues(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host := inventoryExec(t, database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.71') RETURNING id")
	for _, value := range []any{nil, "00:00:00:00:00:01", "02:00:00:00:00:ff", "fe:ff:ff:ff:ff:ff"} {
		_, err := database.ExecContext(ctx, insertObservedMAC, host, uuid.New(), value)
		require.NoError(t, err, "valid snapshot %v", value)
	}
	for _, value := range []string{"00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "01:00:5e:00:00:01", "33:33:00:00:00:01"} {
		_, err := database.ExecContext(ctx, insertObservedMAC, host, uuid.New(), value)
		pgErr := pq.As(err, pqerror.CheckViolation)
		require.NotNil(t, pgErr, "invalid snapshot %s: %v", value, err)
		require.Equal(t, "host_observations_individual_mac", pgErr.Constraint)
	}
}
