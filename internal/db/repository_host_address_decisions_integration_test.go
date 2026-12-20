//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (f *macConflictFixture) reviewSeparate(t *testing.T) HostAddressDecision {
	t.Helper()
	row := f.pending(t, 0, 1, 1)[0]
	require.Len(t, row.EvidenceVersion, 64)
	return HostAddressDecision{Action: decisionSeparate, EvidenceVersion: row.EvidenceVersion}
}

func (f *macConflictFixture) addressAudit(t *testing.T) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot,
		"SELECT COALESCE(jsonb_agg(d), '[]')::text FROM host_address_decisions d"))
	return snapshot
}

func TestHostAddressDecisionSeparate(t *testing.T) {
	f := newMACConflictFixture(t)
	latest := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	for _, age := range []time.Duration{2 * time.Hour, time.Hour} {
		delayed := f.report(macConflictCandidate)
		delayed.ObservedAt = latest.ObservedAt.Add(-age)
		_, err = f.repo.RecordMACConflict(f.ctx, delayed)
		require.NoError(t, err)
	}
	decision := f.reviewSeparate(t)
	actor := DecisionActor{Kind: "oidc", OIDCIssuer: "https://login.test", OIDCSubject: "reviewer"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	assert.Empty(t, f.pending(t, 0, 5, 0))
	var saved int
	require.NoError(t, f.database.GetContext(f.ctx, &saved, `SELECT count(*) FROM host_address_decisions d
		JOIN host_address_candidates c ON c.host_id=d.host_id AND c.id=d.candidate_id
		WHERE d.host_id=$1 AND d.candidate_id=$2 AND d.action='keep_separate' AND d.basis_version=$3
		AND d.observed_ip=$4 AND d.incumbent_device_id=$5 AND d.evidence_key=c.evidence_key
		AND d.incumbent_evidence=c.incumbent_evidence AND d.candidate_evidence=c.candidate_evidence
		AND d.observation_kind='enrichment' AND d.observer_kind='agent' AND d.observer_id=$6
		AND d.run_id=$7 AND d.observer_name=$8 AND d.observed_at=$9
		AND d.actor_kind='oidc' AND d.oidc_issuer=$10 AND d.oidc_subject=$11`,
		f.host, id, decision.EvidenceVersion, latest.ObservedIP, f.device, latest.ObserverID,
		latest.RunID, latest.ObserverName, latest.ObservedAt, actor.OIDCIssuer, actor.OIDCSubject))
	require.Equal(t, 1, saved)
	audit := f.addressAudit(t)
	repeat := f.report(macConflictCandidate)
	repeat.ObservedAt = latest.ObservedAt.Add(time.Hour)
	again, err := f.repo.RecordMACConflict(f.ctx, repeat)
	require.NoError(t, err)
	assert.Equal(t, id, again)
	assert.Len(t, f.observations(t), 4)
	assert.Empty(t, f.pending(t, 0, 1, 0))
	retry := DecisionActor{Kind: "config_key"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, retry))
	changed := decision
	changed.EvidenceVersion = "different"
	assert.True(t, apierrors.IsConflict(f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, changed, retry)))
	other, err := f.repo.RecordMACConflict(f.ctx, f.report("02:00:00:00:00:77"))
	require.NoError(t, err)
	assert.Equal(t, other, f.pending(t, 0, 1, 1)[0].ID)
	f.assertUntouched(t)
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=NOW() WHERE id=$1", f.host)
	require.NoError(t, err)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, retry))
	assert.Equal(t, audit, f.addressAudit(t))
}

func TestHostAddressDecisionStale(t *testing.T) {
	f := newMACConflictFixture(t)
	latest := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	older := f.report(macConflictCandidate)
	older.ObservedAt = latest.ObservedAt.Add(-2 * time.Hour)
	_, err = f.repo.RecordMACConflict(f.ctx, older)
	require.NoError(t, err)
	decision := f.reviewSeparate(t)
	actor := DecisionActor{Kind: "config_key"}
	check := func() {
		t.Helper()
		err := f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor)
		require.True(t, apierrors.IsConflict(err), "%v", err)
		assert.Equal(t, "[]", f.addressAudit(t))
	}
	// Only the count changes when a report arrives between the first and latest.
	middle := f.report(macConflictCandidate)
	middle.ObservedAt = latest.ObservedAt.Add(-time.Hour)
	_, err = f.repo.RecordMACConflict(f.ctx, middle)
	require.NoError(t, err)
	check()
	decision = f.reviewSeparate(t)
	assert.True(t, apierrors.IsNotFound(f.repo.DecideHostAddressCandidate(f.ctx, uuid.New(), id, decision, actor)))
	assert.True(t, apierrors.IsConflict(f.repo.DecideHostAddressCandidate(f.ctx, f.other, id, decision, actor)))
	assert.True(t, apierrors.IsConflict(f.repo.DecideHostAddressCandidate(f.ctx, f.host, uuid.New(), decision, actor)))
	// An incomplete reviewer cannot save the audit or consume the candidate.
	require.Error(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, DecisionActor{Kind: "oidc"}))
	assert.Equal(t, decision, f.reviewSeparate(t))
	f.assertUntouched(t)
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	check()
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$2,mac_address=$3 WHERE id=$1",
		f.host, f.device, macConflictCandidate)
	require.NoError(t, err)
	check()
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$2,retired_at=NOW() WHERE id=$1",
		f.host, macConflictIncumbent)
	require.NoError(t, err)
	check()
}

func TestHostAddressDecisionAdditionalEvidence(t *testing.T) {
	f := newMACConflictFixture(t)
	id, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)
	decision := f.reviewSeparate(t)
	_, err = f.database.ExecContext(f.ctx, `UPDATE host_address_candidates
		SET candidate_evidence=candidate_evidence || '{"extra":"unknown"}' WHERE id=$1`, id)
	require.NoError(t, err)
	assert.Empty(t, f.pending(t, 0, 1, 1)[0].EvidenceVersion)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, DecisionActor{Kind: "config_key"})
	assert.True(t, apierrors.IsConflict(err))
	assert.Equal(t, "[]", f.addressAudit(t))
}

func TestHostAddressDecisionConcurrentRetry(t *testing.T) {
	f := newMACConflictFixture(t)
	id, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)
	decision := f.reviewSeparate(t)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			actor := DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString()}
			results <- f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor)
		}()
	}
	close(start)
	for range 2 {
		assert.NoError(t, <-results)
	}
	var keys []uuid.UUID
	require.NoError(t, f.database.SelectContext(f.ctx, &keys, "SELECT api_key_id FROM host_address_decisions"))
	assert.Len(t, keys, 1)
	f.assertUntouched(t)
}
