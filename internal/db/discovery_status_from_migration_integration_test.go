//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const discoveryStatusMigration = "073_discovery_status_from.sql"

func TestDiscoveryStatusFromUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, discoveryStatusMigration)
	host := inventoryExec(t, database, "INSERT INTO hosts(ip_address,status) VALUES ('192.0.2.73','down') RETURNING id")
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	// Even a real status transition alongside a legacy observation is
	// insufficient to credit that run. Preserve the separate origin marker.
	const legacy = `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
		 observed_at, created_host)
		VALUES ($1,'192.0.2.73','discovery',$2,` + serverObserverSQL + `,now(),$3)`
	origin := uuid.New()
	exec(legacy, host, origin, true)
	exec("UPDATE hosts SET status='up' WHERE id=$1", host)
	exec(legacy, host, uuid.New(), false)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, discoveryStatusMigration))
	exec(legacy, host, uuid.New(), false) // an older writer after upgrade

	const transition = `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
		 observed_at, discovery_status_from)
		VALUES ($1,'192.0.2.73','discovery',$2,` + serverObserverSQL + `,now(),$3)`
	run := uuid.New()
	exec(transition, host, run, "down")
	_, err := database.ExecContext(ctx, transition, host, run, "gone")
	assert.NotNil(t, pq.As(err, pqerror.UniqueViolation), "a replay cannot rewrite a transition: %v", err)

	// A later unrelated status change and a replacement at the address must
	// not move the transition or change its original status.
	exec("UPDATE hosts SET status='gone', retired_at=now() WHERE id=$1", host)
	exec("INSERT INTO hosts(ip_address) VALUES ('192.0.2.73')")
	script, err := migrationFiles.ReadFile(discoveryStatusMigration)
	require.NoError(t, err)
	exec(string(script))
	exec("ALTER TABLE host_observations VALIDATE CONSTRAINT " + discoveryStatusFromCheck)

	var total, created, changed, unmarked int
	require.NoError(t, database.QueryRowContext(ctx, `SELECT count(*),
		count(*) FILTER (WHERE host_id=$1 AND run_id=$2 AND created_host),
		count(*) FILTER (WHERE host_id=$1 AND run_id=$3 AND discovery_status_from='down'),
		count(*) FILTER (WHERE discovery_status_from IS NULL)
		FROM host_observations`, host, origin, run).Scan(&total, &created, &changed, &unmarked))
	assert.Equal(t, 4, total)
	assert.Equal(t, 1, created)
	assert.Equal(t, 1, changed)
	assert.Equal(t, 3, unmarked)

	// On this small fixture ANALYZE covers every row. Only creation and
	// the recorded transition should have entries in the run index.
	exec("ANALYZE host_observations")
	var entries int
	require.NoError(t, database.GetContext(ctx, &entries, `SELECT reltuples::int FROM pg_class
		WHERE oid='idx_host_observations_discovery_changes'::regclass`))
	assert.Equal(t, 2, entries)
}
