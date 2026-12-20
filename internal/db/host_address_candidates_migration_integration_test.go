//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostAddressCandidatesMigration(t *testing.T) {
	ctx := t.Context()
	const migration = "067_host_address_candidates.sql"
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	owner := inventoryExec(t, database, `INSERT INTO hosts(ip_address, device_id, mac_address, custom_name, tags)
		VALUES ($1, $2, '02:00:00:00:00:11', 'Office', '{keep}') RETURNING id`, currentAddrIP, device)
	exec(`INSERT INTO host_observations
		(host_id, observed_ip, device_id_at_observation, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, $3, 'discovery', $4, `+serverObserverSQL+`, NOW())`, owner, currentAddrIP, device, uuid.New())
	before := hostHistorySnapshot(ctx, t, database, owner)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	assertCandidateRows(t, database, 0, 0)
	candidate := inventoryExec(t, database, `INSERT INTO host_address_candidates
		(host_id, evidence_key, incumbent_device_id, incumbent_evidence, candidate_evidence)
		VALUES ($1, 'printer-change', $2, '{"mac":"02:00:00:00:00:11","name":"printer.local"}',
			'{"mac":"02:00:00:00:00:22","name":"tablet.local"}') RETURNING id`, owner, device)
	job := inventoryExec(t, database, `INSERT INTO scan_jobs(status, started_at, completed_at)
		VALUES ('completed', NOW(), NOW()) RETURNING id`)
	// A delayed report from a second source belongs to the same comparison.
	exec(`INSERT INTO host_address_candidate_observations
		(host_id, candidate_id, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'scan', $3, `+serverObserverSQL+`, NOW()),
		       ($1, $2, 'enrichment', $4, 'agent', $5, 'Office', NOW() - interval '1 day')`,
		owner, candidate, job, uuid.New(), uuid.New())
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	assertCandidateRows(t, database, 1, 2)
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, owner))
	// A candidate report alone must not add a job to the incumbent's history.
	page, total, err := NewHostRepository(database).GetHostScans(ctx, owner, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, page)

	exec("DELETE FROM scan_jobs WHERE id=$1", job)
	exec("DELETE FROM devices WHERE id=$1", device)
	exec("UPDATE hosts SET retired_at=NOW() WHERE id=$1", owner)
	_, err = database.ExecContext(ctx, "INSERT INTO hosts(ip_address) VALUES ($1)", currentAddrIP)
	assertIPConstraint(t, err, "unique_ip_address")
	assertCandidateRows(t, database, 1, 2)
	var names []string
	require.NoError(t, database.SelectContext(ctx, &names, `SELECT o.observer_name
		FROM host_address_candidates c JOIN host_address_candidate_observations o
			ON (c.host_id, c.id) = (o.host_id, o.candidate_id)
		WHERE c.host_id=$1 AND c.incumbent_device_id=$2
			AND c.incumbent_evidence->>'name'='printer.local' AND c.candidate_evidence->>'name'='tablet.local'
		ORDER BY o.observed_at DESC`, owner, device))
	assert.Equal(t, []string{"Scanorama server", "Office"}, names)

	// Simulate the later cutover in this scratch database only.
	exec("ALTER TABLE hosts DROP CONSTRAINT unique_ip_address")
	successor := inventoryExec(t, database, insertCandidateOwner, currentAddrIP)
	var inherited int
	require.NoError(t, database.GetContext(ctx, &inherited,
		"SELECT count(*) FROM host_address_candidates WHERE host_id=$1", successor))
	assert.Zero(t, inherited)
	assertCandidateRows(t, database, 1, 2)

	exec("DELETE FROM hosts WHERE id=$1", owner)
	assertCandidateRows(t, database, 0, 0)
}

func assertCandidateRows(t *testing.T, database *DB, candidates, observations int) {
	t.Helper()
	var gotCandidates, gotObservations int
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM host_address_candidates),
		(SELECT count(*) FROM host_address_candidate_observations)`).Scan(&gotCandidates, &gotObservations))
	assert.Equal(t, candidates, gotCandidates)
	assert.Equal(t, observations, gotObservations)
}
