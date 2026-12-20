//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestInventoryDiscoveryObservationScope(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	f.overlappingRun(t)
	run := f.startRun(t)
	original := f.report(t, run, discoveryInventoryIP, "")
	h := f.record(t, original)
	f.finishRun(t, run)
	second := f.startRun(t)
	f.exec(t, "UPDATE discovery_jobs SET method='tcp' WHERE id=$1", second)
	update := f.report(t, second, discoveryInventoryIP, discoveryInventoryMAC)
	require.Equal(t, h.HostID, f.record(t, update).HostID)
	f.finishRun(t, second)
	f.exec(t, "DELETE FROM networks WHERE id=$1", f.network)
	assert.True(t, f.record(t, original).Replay)
	assert.True(t, f.record(t, update).Replay)
	var created, updated int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT
        count(*) FILTER (WHERE created_host AND discovery_method='ping' AND observed_mac IS NULL),
        count(*) FILTER (WHERE NOT created_host AND discovery_method='tcp' AND observed_mac=$4)
        FROM host_observations WHERE host_id=$1 AND observed_network_id=$2 AND observed_network=$3`,
		h.HostID, f.network, discoveryInventoryCIDR, discoveryInventoryMAC).Scan(&created, &updated))
	assert.Equal(t, 1, created)
	assert.Equal(t, 1, updated)
}

func TestEnrichmentScopeRetry(t *testing.T) {
	for _, mac := range []string{macConflictIncumbent, macConflictCandidate} {
		t.Run(mac, func(t *testing.T) {
			f, network := enrichmentFixture(t, false)
			nested := insertDiscoveryTestNetwork(f.ctx, t, f.database, "lab", "192.0.2.128/25")
			target := f.target(t, network)
			other := f.target(t, nested)
			report := f.report(mac)
			result, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
			require.NoError(t, err)
			_, err = f.repo.RecordMACEnrichment(f.ctx, other, report)
			assert.True(t, apierrors.IsConflict(err), "different network ID: %v", err)
			_, err = f.database.ExecContext(f.ctx, "UPDATE networks SET cidr='192.0.2.0/23' WHERE id=$1", network)
			require.NoError(t, err)
			changed := f.target(t, network)
			_, err = f.repo.RecordMACEnrichment(f.ctx, changed, report)
			assert.True(t, apierrors.IsConflict(err), "different network prefix: %v", err)
			if mac == macConflictCandidate {
				require.NotEqual(t, uuid.Nil, result.CandidateID)
				_, err = f.repo.RecordMACConflict(f.ctx, report)
				assert.True(t, apierrors.IsConflict(err), "retry missing its original scope: %v", err)
				require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, result.CandidateID,
					f.reviewMerge(t), DecisionActor{Kind: "config_key"}))
				_, err = f.repo.RecordMACEnrichment(f.ctx, other, report)
				assert.True(t, apierrors.IsConflict(err), "wrong network after merge: %v", err)
			}
			replay, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
			require.NoError(t, err)
			assert.True(t, replay.Replay)
			assert.Equal(t, result.CandidateID, replay.CandidateID)
			var matches bool
			require.NoError(t, f.database.GetContext(f.ctx, &matches, `SELECT count(*)=1 AND bool_and(
                observed_network_id IS NOT DISTINCT FROM $1
                AND observed_network IS NOT DISTINCT FROM '192.0.2.0/24'::cidr
                AND discovery_method IS NULL) FROM host_observations WHERE host_id=$2`, network, f.host))
			assert.True(t, matches)
		})
	}
}

func TestMixedReportScopesSurviveReview(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,mac_address) VALUES ($1,$2) RETURNING id",
		discoveryInventoryIP, discoveryInventoryMAC)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryOther)
	candidate := f.record(t, r).CandidateID
	nested := insertDiscoveryTestNetwork(f.ctx, t, f.database, "lab", "198.51.100.0/25")
	target, err := f.repo.GetMACEnrichmentTarget(f.ctx, nested, host, false)
	require.NoError(t, err)
	e := MACEnrichmentReport{HostID: host, RunID: r.RunID, ObservedIP: r.ObservedIP, MAC: r.MAC,
		ObserverID: uuid.New(), ObserverName: "Lab", ObservedAt: f.now(t)}
	result, err := f.repo.RecordMACEnrichment(f.ctx, target, e)
	require.NoError(t, err)
	require.Equal(t, candidate, result.CandidateID)
	f.exec(t, "DELETE FROM discovery_jobs WHERE id=$1", r.RunID)
	f.exec(t, "DELETE FROM networks")
	check := func(source string) {
		t.Helper()
		var discovered, enriched int
		require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT
            count(*) FILTER (WHERE observation_kind='discovery' AND observed_network_id=$1
                AND observed_network=$2 AND discovery_method='ping'),
            count(*) FILTER (WHERE observation_kind='enrichment' AND observed_network_id=$3
                AND observed_network='198.51.100.0/25' AND discovery_method IS NULL)
            FROM `+source+` WHERE host_id=$4 AND observed_ip=$5 AND run_id=$6`,
			f.network, discoveryInventoryCIDR, nested, host, r.ObservedIP, r.RunID).Scan(&discovered, &enriched))
		assert.Equal(t, 1, discovered, source)
		assert.Equal(t, 1, enriched, source)
	}
	check("host_address_candidate_observations")
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	d := HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, host, candidate, d, DecisionActor{Kind: "config_key"}))
	check("host_observations")
	check("host_address_candidate_observations")
}

func TestLegacyEnrichmentScope(t *testing.T) {
	f, network := enrichmentFixture(t, false)
	report := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	var unscoped bool
	require.NoError(t, f.database.GetContext(f.ctx, &unscoped, `SELECT observed_ip=$1 AND observed_network IS NULL
        AND observed_network_id IS NULL AND discovery_method IS NULL FROM host_address_candidate_observations
        WHERE candidate_id=$2`, report.ObservedIP, id))
	assert.True(t, unscoped)

	// Before 075 the hold-only path had no IP snapshot. An exact retry
	// and a later merge must not backfill scope from the current target.
	_, err = f.database.ExecContext(f.ctx, "UPDATE host_address_candidate_observations SET observed_ip=NULL")
	require.NoError(t, err)
	target := f.target(t, network)
	replay, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
	require.NoError(t, err)
	require.True(t, replay.Replay)
	require.Equal(t, id, replay.CandidateID)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, f.reviewMerge(t),
		DecisionActor{Kind: "config_key"}))
	require.NoError(t, f.database.GetContext(f.ctx, &unscoped, `SELECT observed_ip=$1 AND observed_network IS NULL
        AND observed_network_id IS NULL AND discovery_method IS NULL FROM host_observations WHERE host_id=$2`,
		report.ObservedIP, f.host))
	assert.True(t, unscoped)
}

func TestConflictingReportAddress(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	decision := f.reviewMerge(t)
	_, err = f.database.ExecContext(f.ctx,
		"UPDATE host_address_candidate_observations SET observed_ip=$1", macConflictOtherIP)
	require.NoError(t, err)
	row := f.pending(t, 0, 1, 1)[0]
	assert.True(t, row.IncumbentChanged)
	assert.Empty(t, row.EvidenceVersion)
	assert.False(t, row.MergeAvailable)
	assert.False(t, row.ReplaceAvailable)
	_, err = f.repo.RecordMACConflict(f.ctx, report)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, DecisionActor{Kind: "config_key"})
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	f.assertUntouched(t)
}
