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

func TestHostAddressAcceptedEvidence(t *testing.T) {
	f := newMACConflictFixture(t)
	held := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, held)
	require.NoError(t, err)
	current := func() HostAddressCandidate { return f.pending(t, 0, 1, 1)[0] }
	original := current()
	require.Nil(t, original.IncumbentFirstReport)
	require.Nil(t, original.IncumbentLatestReport)

	record := func(host uuid.UUID, ip string, mac any, report HostAddressReport) {
		t.Helper()
		_, err := f.database.ExecContext(f.ctx, `INSERT INTO host_observations
			(host_id, observed_ip, observed_mac, observation_kind, run_id, observer_kind, observer_id,
			 observer_name, observed_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			host, ip, mac, report.ObservationKind, report.RunID, report.ObserverKind,
			report.ObserverID, report.ObserverName, report.ObservedAt)
		require.NoError(t, err)
	}
	sighting := func(name string, delta time.Duration) HostAddressReport {
		return HostAddressReport{
			ObservationKind: "discovery", RunID: uuid.New(), ObserverKind: "agent",
			ObserverID: uuid.New(), ObserverName: name, ObservedAt: held.ObservedAt.Add(delta),
		}
	}
	// Neither address reuse nor missing evidence should attribute a MAC to an observer.
	record(f.other, macConflictIP, macConflictIncumbent, sighting("Other host", time.Hour))
	record(f.host, macConflictOtherIP, macConflictIncumbent, sighting("Other IP", time.Hour))
	record(f.host, macConflictIP, macConflictCandidate, sighting("Other MAC", time.Hour))
	record(f.host, macConflictIP, nil, sighting("Legacy", time.Hour))
	assert.Equal(t, original, current())

	latest := sighting("Latest", time.Minute)
	record(f.host, macConflictIP, macConflictIncumbent, latest)
	single := current()
	assert.Equal(t, &latest, single.IncumbentFirstReport)
	assert.Equal(t, &latest, single.IncumbentLatestReport)
	assert.NotEqual(t, original.EvidenceVersion, single.EvidenceVersion)
	decision := f.reviewSeparate(t)

	first := sighting("Delayed", -time.Hour)
	record(f.host, macConflictIP, macConflictIncumbent, first)
	both := current()
	assert.Equal(t, &first, both.IncumbentFirstReport)
	assert.Equal(t, &latest, both.IncumbentLatestReport)
	assert.Equal(t, original.FirstReport, both.FirstReport)
	assert.Equal(t, original.LatestReport, both.LatestReport)
	assert.Equal(t, int64(1), both.ReportCount)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, DecisionActor{Kind: "config_key"})
	require.True(t, apierrors.IsConflict(err), "%v", err)
	assert.Equal(t, "[]", f.addressAudit(t))

	// Unshown sightings leave the exact same comparison available.
	record(f.host, macConflictIP, macConflictIncumbent, sighting("Middle", 0))
	assert.Equal(t, both, current())
	require.NoError(t, NewDeviceRepository(f.database).DetachHost(f.ctx, f.device, f.host))
	stale := current()
	require.True(t, stale.IncumbentChanged)
	assert.Nil(t, stale.IncumbentFirstReport)
	assert.Nil(t, stale.IncumbentLatestReport)
	assert.Empty(t, stale.EvidenceVersion)
}

func TestHostAddressAcceptedEvidenceTies(t *testing.T) {
	f := newMACConflictFixture(t)
	held := f.report(macConflictCandidate)
	_, err := f.repo.RecordMACConflict(f.ctx, held)
	require.NoError(t, err)
	// Run identifiers are scoped to an observation kind.
	_, err = f.database.ExecContext(f.ctx, `INSERT INTO host_observations
		(host_id, observed_ip, observed_mac, observation_kind, run_id, observer_kind, observer_id,
		 observer_name, observed_at)
		SELECT $1, $2, $3, kind, $4, 'server', $5, 'Local', $6
		FROM unnest(ARRAY['scan','discovery']) AS kind`,
		f.host, macConflictIP, macConflictIncumbent, uuid.New(), serverObserverID, held.ObservedAt)
	require.NoError(t, err)
	row := f.pending(t, 0, 1, 1)[0]
	require.NotNil(t, row.IncumbentFirstReport)
	require.NotNil(t, row.IncumbentLatestReport)
	assert.Equal(t, "scan", row.IncumbentFirstReport.ObservationKind)
	assert.Equal(t, "discovery", row.IncumbentLatestReport.ObservationKind)
}
