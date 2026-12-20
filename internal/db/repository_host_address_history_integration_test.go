//go:build integration

package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (f *macConflictFixture) addressHistory(
	t *testing.T, host uuid.UUID, offset, limit, total int,
) []HostAddressDecisionRecord {
	t.Helper()
	rows, count, err := f.repo.GetHostAddressDecisions(f.ctx, host, offset, limit)
	require.NoError(t, err)
	require.Equal(t, int64(total), count)
	require.NotNil(t, rows)
	require.Len(t, rows, min(limit, max(total-offset, 0)))
	return rows
}

func TestHostAddressHistorySnapshot(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	f.addressHistory(t, f.host, 0, 5, 0)
	_, _, err = f.repo.GetHostAddressDecisions(f.ctx, uuid.New(), 0, 5)
	assert.True(t, apierrors.IsNotFound(err))
	actor := DecisionActor{Kind: "oidc", OIDCIssuer: "https://issuer.test", OIDCSubject: "private-reviewer"}
	decision := f.reviewSeparate(t)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	row := f.addressHistory(t, f.host, 0, 5, 1)[0]
	var decided time.Time
	require.NoError(t, f.database.GetContext(f.ctx, &decided, "SELECT decided_at FROM host_address_decisions"))
	assert.Equal(t, HostAddressDecisionRecord{
		CandidateID: id, IPAddress: macConflictIP, IncumbentDeviceID: &f.device, Action: decisionSeparate,
		IncumbentMAC: macConflictIncumbent, CandidateMAC: macConflictCandidate,
		Report: HostAddressReport{ObservationKind: "enrichment", RunID: report.RunID,
			ObserverKind: "agent", ObserverID: report.ObserverID, ObserverName: report.ObserverName,
			ObservedAt: report.ObservedAt},
		ActorKind: actor.Kind, DecidedAt: decided.UTC(),
	}, row)
	raw, err := json.Marshal(row)
	require.NoError(t, err)
	for _, private := range []string{actor.OIDCIssuer, actor.OIDCSubject, decision.EvidenceVersion,
		"evidence_key", "basis_version", "api_key_id", "oidc_issuer", "oidc_subject"} {
		assert.NotContains(t, string(raw), private)
	}

	later := f.report(macConflictCandidate)
	later.ObservedAt = report.ObservedAt.Add(time.Hour)
	later.ObserverName = "New observer"
	_, err = f.repo.RecordMACConflict(f.ctx, later)
	require.NoError(t, err)
	assert.Equal(t, row, f.addressHistory(t, f.host, 0, 5, 1)[0])
	f.assertUntouched(t)
	f.addressHistory(t, f.other, 0, 5, 0)

	// Reuse the address in this scratch database only. The successor cannot
	// inherit a decision, even after removal of the underlying candidate.
	_, err = f.database.ExecContext(f.ctx, "DELETE FROM host_address_candidates WHERE id=$1", id)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx,
		"UPDATE hosts SET device_id=NULL, mac_address=NULL, retired_at=now() WHERE id=$1", f.host)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	next := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES($1) RETURNING id", macConflictIP)
	f.addressHistory(t, next, 0, 5, 0)
	assert.Equal(t, row, f.addressHistory(t, f.host, 0, 5, 1)[0])
}

func TestHostAddressHistoryPaging(t *testing.T) {
	f := newMACConflictFixture(t)
	f.database.SetMaxOpenConns(1)
	_, err := f.database.ExecContext(f.ctx, "SET TIME ZONE 'Pacific/Auckland'")
	require.NoError(t, err)
	// Check UTC serialization even when the session clock crosses year 10000.
	observed := time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	ids := []uuid.UUID{
		uuid.MustParse("00000000-0000-0000-0000-000000000003"),
		uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		uuid.MustParse("00000000-0000-0000-0000-000000000002"),
	}
	for i, id := range ids {
		fields := newAddressDecision()
		fields["host_id"], fields["candidate_id"], fields["evidence_key"] = f.host, id, id.String()
		fields["incumbent_device_id"], fields["observed_at"] = nil, observed
		fields["observed_ip"] = macConflictIP
		fields["incumbent_evidence"] = `{"other":"sensitive"}`
		fields["candidate_evidence"] = `{"mac":{"unexpected":"sensitive"}}`
		_, err = f.database.NamedExecContext(f.ctx, insertAddressDecision, fields)
		require.NoError(t, err)
		// Latest decision first, then candidate ID ascending for tied times.
		_, err = f.database.ExecContext(f.ctx,
			"UPDATE host_address_decisions SET decided_at=to_timestamp($1) WHERE candidate_id=$2",
			2-min(i, 1), id)
		require.NoError(t, err)
	}
	for offset, id := range ids {
		row := f.addressHistory(t, f.host, offset, 1, 3)[0]
		assert.Equal(t, id, row.CandidateID)
		assert.Equal(t, observed, row.Report.ObservedAt)
		assert.Nil(t, row.IncumbentDeviceID)
		assert.Empty(t, row.IncumbentMAC)
		assert.Empty(t, row.CandidateMAC)
		assert.Equal(t, "api_key", row.ActorKind)
		assert.Equal(t, "merge", row.Action)
	}
	f.addressHistory(t, f.host, 3, 1, 3)
}
