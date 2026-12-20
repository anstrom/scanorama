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

const (
	sharedMACMigration = "079_shared_discovery_macs.sql"
	sharedMAC          = "00:11:22:33:44:55"
	sharedMACCount     = "SELECT address_count FROM shared_discovery_macs WHERE observed_mac=$1 AND run_id=$2"
)

func TestSharedDiscoveryMACUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, sharedMACMigration)
	f := seedLocalAssignmentEvidence(t, database)
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	before := f.snapshot(t)
	// A second address replied in the original run. There is no job row.
	other := inventoryExec(t, database, insertCandidateOwner, "198.51.100.12")
	f.exec(t, `INSERT INTO host_observations
        (host_id,run_id,observation_kind,observed_ip,observed_mac,observer_kind,observer_id,observer_name,observed_at)
        SELECT $1,run_id,observation_kind,'198.51.100.12',observed_mac,
               observer_kind,observer_id,observer_name,observed_at
        FROM host_observations WHERE run_id=$2`, other, f.priorRun)
	f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp(),mac_address=NULL WHERE id=$1", other)
	// The candidate index must tolerate old JSON that isn't a MAC report.
	host, candidate := scopeOwner(t, database)
	f.exec(t, `UPDATE host_address_candidates SET candidate_evidence='{"mac":{"name":"other"}}' WHERE id=$1`,
		candidate)
	f.exec(t, heldScope, host, f.priorRun, "discovery", scopeIP, nil, nil, nil, candidate)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, sharedMACMigration))
	script, err := migrationFiles.ReadFile(sharedMACMigration)
	require.NoError(t, err)
	f.exec(t, string(script))
	assert.JSONEq(t, before, f.snapshot(t))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, sharedMACCount, sharedMAC, f.priorRun))
	assert.Equal(t, 2, count)
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM shared_discovery_macs"))
	assert.Equal(t, 1, count)
}

func TestSharedDiscoveryMACReports(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	// Use the local writer so both pending reports are real review candidates.
	const third = "198.51.100.12"
	f.exec(t, `INSERT INTO hosts (ip_address,mac_address) VALUES ($1,$2),($3,$4)`,
		discoveryInventoryIP, discoveryInventoryMAC, discoveryInventoryNewIP, discoveryInventoryOther)
	h := f.localResult(t, "00-11-22-33-44-55")
	first := f.recordLocal(t, h)
	require.Equal(t, inventoryHeld, first.Outcome)
	assert.True(t, f.recordLocal(t, h).Replay)
	check := func(want int) {
		t.Helper()
		var count int
		require.NoError(t, f.database.GetContext(f.ctx, &count,
			"SELECT COALESCE(("+sharedMACCount+"),0)", sharedMAC, h.RunID))
		assert.Equal(t, want, count)
	}
	check(0)
	// Merge keeps the candidate and creates a sighting at the same IP.
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, first.HostID, 0, 5)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, first.HostID, first.CandidateID,
		HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion},
		DecisionActor{Kind: "config_key"}))
	check(0)
	h.IPAddress = discoveryInventoryNewIP
	second := f.recordLocal(t, h)
	require.Equal(t, inventoryHeld, second.Outcome)
	check(2)
	h.IPAddress = third
	require.Equal(t, inventoryCreated, f.recordLocal(t, h).Outcome)
	check(3)
	f.finishRun(t, h.RunID)
	f.exec(t, "DELETE FROM discovery_jobs WHERE id=$1", h.RunID)
	check(3)
}

func TestSharedDiscoveryMACBlocksEvidence(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	host, candidate := scopeOwner(t, database)
	f.exec(t, `UPDATE host_address_candidates SET candidate_evidence=jsonb_build_object('mac',$1::text)
        WHERE id=$2`, sharedMAC, candidate)
	for _, tc := range []struct {
		name    string
		run     uuid.UUID
		kind    string
		ip      any
		blocked bool
	}{
		{"same MAC in original run", f.priorRun, "discovery", scopeIP, true},
		{"same MAC in new run", f.run, "discovery", scopeIP, true},
		{"different run", uuid.New(), "discovery", scopeIP, false},
		{"unrelated enrichment", f.run, "enrichment", scopeIP, false},
		{"legacy report without IP", f.run, "discovery", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer rollbackTx(tx)
			_, err = tx.ExecContext(ctx, heldScope, host, tc.run, tc.kind, tc.ip, nil, nil, nil, candidate)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
			if !tc.blocked {
				require.NoError(t, err)
				return
			}
			violation := pq.As(err, pqerror.CheckViolation)
			require.NotNil(t, violation, "%v", err)
			assert.Equal(t, "assignment_mac_not_shared", violation.Constraint)
		})
	}
	assert.JSONEq(t, "[]", f.snapshot(t))
}

func TestSharedDiscoveryMACPriorConflict(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	// Neither sighting in this independent run was accepted. Both reports
	// still matter, even if the two runs considered for a link look clean.
	run := uuid.New()
	for _, ip := range []string{"198.51.100.31", "198.51.100.32"} {
		host := inventoryExec(t, database, insertCandidateOwner, ip)
		c := newAddressCandidate(host, "conflicting")
		c.candidate = `{"mac":"00:11:22:33:44:55"}`
		id, err := c.insert(ctx, database)
		require.NoError(t, err)
		f.exec(t, heldScope, host, run, "discovery", ip, nil, nil, nil, id)
	}
	var count int
	require.NoError(t, database.GetContext(ctx, &count, sharedMACCount, sharedMAC, run))
	assert.Equal(t, 2, count)
	_, err := database.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	requireCandidateError(t, err, pqerror.CheckViolation, "earlier shared MAC")
	// Other MACs remain eligible for their own assignments.
	f.exec(t, "UPDATE host_observations SET observed_mac='00:11:22:33:44:56'")
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
}
