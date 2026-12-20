//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostAddressDecisionsMigration(t *testing.T) {
	ctx := t.Context()
	const migration = "068_host_address_decisions.sql"
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Office') RETURNING id")
	host := inventoryExec(t, database, `INSERT INTO hosts(ip_address, device_id, custom_name, tags)
		VALUES ($1, $2, 'Printer', '{office}') RETURNING id`, currentAddrIP, device)
	pending := newAddressCandidate(host, "office-change")
	pending.incumbentDevice = device
	candidate, err := pending.insert(ctx, database)
	require.NoError(t, err)
	run := inventoryExec(t, database, `INSERT INTO scan_jobs(status, started_at, completed_at)
		VALUES ('completed', NOW(), NOW()) RETURNING id`)
	report := newCandidateObservation(host, candidate, run, "scan")
	report.observerKind, report.observerName = "agent", "Office"
	require.NoError(t, report.insert(ctx, database))
	before := hostHistorySnapshot(ctx, t, database, host)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM host_address_decisions"))
	assert.Zero(t, count, "a pending comparison is not a decision")
	assertCandidateRows(t, database, 1, 1)
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, host))

	// Snapshot the evidence while it still exists, including the observer
	// independently of the reviewer. The audit must not require a live join.
	exec(`INSERT INTO host_address_decisions
		(host_id, candidate_id, observed_ip, incumbent_device_id, action, evidence_key, basis_version,
		 incumbent_evidence, candidate_evidence, observation_kind, run_id, observer_kind, observer_id,
		 observer_name, observed_at, actor_kind, oidc_issuer, oidc_subject)
		SELECT h.id, c.id, h.ip_address, c.incumbent_device_id, 'keep_separate', c.evidence_key, 'v1',
		       c.incumbent_evidence, c.candidate_evidence, o.observation_kind, o.run_id, o.observer_kind,
		       o.observer_id, o.observer_name, o.observed_at, 'oidc', 'https://issuer.example', 'reviewer'
		FROM hosts h JOIN host_address_candidates c ON c.host_id=h.id
		JOIN host_address_candidate_observations o ON (o.host_id,o.candidate_id)=(h.id,c.id)
		WHERE h.id=$1 AND c.id=$2`, host, candidate)
	snapshot := func() string {
		t.Helper()
		var audit string
		require.NoError(t, database.GetContext(ctx, &audit, `SELECT to_jsonb(d)::text FROM host_address_decisions d
			WHERE host_id=$1 AND candidate_id=$2 AND decided_at IS NOT NULL AND observer_id=$3
			AND observed_ip=$4 AND incumbent_device_id=$5 AND run_id=$6`, host, candidate, report.observer,
			currentAddrIP, device, run))
		return audit
	}
	audit := snapshot()
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, host))
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	_, err = database.ExecContext(ctx, "INSERT INTO hosts(ip_address) VALUES ($1)", currentAddrIP)
	requireCandidateError(t, err, pqerror.UniqueViolation, "a decision creates no second owner")
	// A retired duplicate bypasses the partial index. Only global uniqueness can reject it.
	_, err = database.ExecContext(ctx, "INSERT INTO hosts(ip_address, retired_at) VALUES ($1, NOW())", currentAddrIP)
	assertIPConstraint(t, err, "unique_ip_address")

	exec("DELETE FROM scan_jobs WHERE id=$1", run)
	exec("DELETE FROM devices WHERE id=$1", device)
	exec("DELETE FROM hosts WHERE id=$1", host)
	assertCandidateRows(t, database, 0, 0)
	assert.JSONEq(t, audit, snapshot(), "pruning the source rows must preserve the complete decision")
}

func TestHostAddressDecisionUniqueness(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	decide := func(host, candidate uuid.UUID, key, action string, successor any) error {
		t.Helper()
		_, err := database.ExecContext(ctx, `INSERT INTO host_address_decisions
			(host_id, candidate_id, observed_ip, action, replacement_host_id, evidence_key, basis_version,
			 incumbent_evidence, candidate_evidence, observation_kind, run_id, observer_kind, observer_id,
			 observer_name, observed_at, actor_kind)
			VALUES ($1,$2,$3,$4,$5,$6,'v1','{"name":"old"}','{"name":"new"}',
				'discovery',$7,`+serverObserverSQL+`,NOW(),'config_key')`,
			host, candidate, currentAddrIP, action, successor, key, uuid.New())
		return err
	}
	first, second, third := uuid.New(), uuid.New(), uuid.New()
	candidate := uuid.New()
	require.NoError(t, decide(first, candidate, "a", "keep_separate", nil))
	requireCandidateError(t, decide(first, candidate, "b", "merge", nil),
		pqerror.UniqueViolation, "cannot change the action for a resolved candidate")
	requireCandidateError(t, decide(first, uuid.New(), "a", "merge", nil),
		pqerror.UniqueViolation, "same evidence under another candidate ID")
	require.NoError(t, decide(first, uuid.New(), "b", "merge", nil))
	require.NoError(t, decide(first, uuid.New(), "c", "replace", second))
	requireCandidateError(t, decide(first, uuid.New(), "d", "replace", third),
		pqerror.UniqueViolation, "one host cannot be retired twice")
	requireCandidateError(t, decide(uuid.New(), uuid.New(), "e", "replace", second),
		pqerror.UniqueViolation, "a successor cannot have two predecessors")

	// A new occupancy at the same address has its own decision history.
	require.NoError(t, decide(second, uuid.New(), "c", "replace", third))
	var owners []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &owners,
		"SELECT host_id FROM host_address_decisions WHERE action='replace'"))
	assert.ElementsMatch(t, []uuid.UUID{first, second}, owners)
}
