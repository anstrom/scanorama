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

const macEnrichmentFill = "02:00:00:00:00:44"

// enrichmentFixture adds the active network that owns macConflictIP, manual
// settings and an open port, and refreshes the untouched-host snapshot.
func enrichmentFixture(t *testing.T, clearMAC bool) (*macConflictFixture, uuid.UUID) {
	t.Helper()
	f := newMACConflictFixture(t)
	network := inventoryExec(t, f.database, `INSERT INTO networks (name, cidr, is_active)
		VALUES ('enrichment', '192.0.2.0/24', true) RETURNING id`)
	_, err := f.database.ExecContext(f.ctx, mergeManualSQL, f.host)
	require.NoError(t, err)
	if clearMAC {
		_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=NULL WHERE id=$1", f.host)
		require.NoError(t, err)
	}
	inventoryPort(t, f.database, inventoryJob(t, f.database, network), f.host, 22)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
	return f, network
}

func (f *macConflictFixture) target(t *testing.T, network uuid.UUID) MACEnrichmentTarget {
	t.Helper()
	target, err := f.repo.GetMACEnrichmentTarget(f.ctx, network, f.host, false)
	require.NoError(t, err)
	require.Equal(t, macConflictIP, target.Address())
	return target
}

func (f *macConflictFixture) openPorts(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.database.GetContext(f.ctx, &n,
		"SELECT count(*) FROM port_scans WHERE host_id=$1", f.host))
	return n
}

// assertAccepted checks one accepted sighting credited to report.
func (f *macConflictFixture) assertAccepted(t *testing.T, report MACConflictReport, mac string) {
	t.Helper()
	history := f.sightings(t)
	require.Equal(t, int64(1), history.Total)
	require.Len(t, history.Data, 1)
	got := history.Data[0]
	assert.Equal(t, "enrichment", got.ObservationKind)
	assert.Equal(t, report.RunID, got.RunID)
	assert.Equal(t, "agent", got.ObserverKind)
	assert.Equal(t, report.ObserverID, got.ObserverID)
	assert.Equal(t, report.ObserverName, got.ObserverName)
	assert.True(t, report.ObservedAt.Equal(got.ObservedAt), "%s", got.ObservedAt)
	assert.Equal(t, macConflictIP, got.ObservedIP)
	assert.Equal(t, &mac, got.ObservedMAC)
	assert.Equal(t, &f.device, got.DeviceIDAtObservation)
	assertCandidateRows(t, f.database, 0, 0)
}

func TestRecordMACEnrichmentFillsEmptyMAC(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	kept := f.kept(t)
	report := f.report(macEnrichmentFill)

	result, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, result.CandidateID)
	assert.False(t, result.Replay)

	f.assertAccepted(t, report, macEnrichmentFill)
	assert.Equal(t, macEnrichmentFill, f.hostMAC(t))
	assert.Equal(t, kept, f.kept(t), "manual vendor, settings, status and times are kept")
	assert.Equal(t, 1, f.openPorts(t))
	assert.Equal(t, []string{macEnrichmentFill}, f.knownMACs(t))

	// A later edit or replacement cannot rewrite what the observer reported.
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$2, retired_at=NOW() WHERE id=$1",
		f.host, macConflictCandidate)
	require.NoError(t, err)
	inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", macConflictIP)
	got := f.sightings(t).Data[0]
	assert.Equal(t, macEnrichmentFill, *got.ObservedMAC)
}

func TestRecordMACEnrichmentMatchingMAC(t *testing.T) {
	f, network := enrichmentFixture(t, false)
	kept := f.kept(t)
	report := f.report("02-00-00-00-00-11")

	result, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, result.CandidateID)
	assert.False(t, result.Replay)

	f.assertAccepted(t, report, macConflictIncumbent)
	assert.Equal(t, macConflictIncumbent, f.hostMAC(t))
	assert.Equal(t, kept, f.kept(t))
	assert.Equal(t, 1, f.openPorts(t))
	assert.Equal(t, []string{macConflictIncumbent}, f.knownMACs(t))
}

func TestRecordMACEnrichmentReplay(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	report := f.report(macEnrichmentFill)
	target := f.target(t, network)
	_, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
	require.NoError(t, err)
	accepted := hostHistorySnapshot(f.ctx, t, f.database, f.host)

	respelled := report
	respelled.MAC = "02-00-00-00-00-44"
	shifted := report
	shifted.ObservedAt = report.ObservedAt.In(time.FixedZone("UTC+2", 2*60*60))
	renamed := report
	renamed.ObserverName = "Renamed agent"
	for name, retry := range map[string]MACConflictReport{
		"exact": report, "equivalent MAC spelling": respelled, "same instant in another zone": shifted,
		"renamed observer": renamed,
	} {
		result, err := f.repo.RecordMACEnrichment(f.ctx, target, retry)
		require.NoError(t, err, name)
		assert.True(t, result.Replay, name)
		assert.Equal(t, uuid.Nil, result.CandidateID, name)
	}

	changedMAC := report
	changedMAC.MAC = "02:00:00:00:00:55"
	changedObserver := report
	changedObserver.ObserverID = uuid.New()
	changedTime := report
	changedTime.ObservedAt = report.ObservedAt.Add(time.Minute)
	for name, retry := range map[string]MACConflictReport{
		"changed MAC": changedMAC, "changed observer": changedObserver, "changed time": changedTime,
	} {
		_, err := f.repo.RecordMACEnrichment(f.ctx, target, retry)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}
	assert.Equal(t, accepted, hostHistorySnapshot(f.ctx, t, f.database, f.host))

	// An exact retry still succeeds after the host is retired.
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=NOW() WHERE id=$1", f.host)
	require.NoError(t, err)
	result, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
	require.NoError(t, err)
	assert.True(t, result.Replay)
	f.assertAccepted(t, report, macEnrichmentFill)
}

func TestRecordMACEnrichmentHoldsDifferingMAC(t *testing.T) {
	f, network := enrichmentFixture(t, false)
	report := f.report(macConflictCandidate)

	result, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, result.CandidateID)
	assert.False(t, result.Replay)
	candidates := f.candidates(t)
	require.Len(t, candidates, 1)
	assert.Equal(t, result.CandidateID, candidates[0].ID)
	assert.Equal(t, macConflictCandidate, candidates[0].CandidateMAC)
	f.assertUntouched(t)

	again, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	assert.Equal(t, result.CandidateID, again.CandidateID)
	assert.True(t, again.Replay)
	assertCandidateRows(t, f.database, 1, 1)
	f.assertUntouched(t)

	decision := f.reviewMerge(t)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, result.CandidateID, decision,
		DecisionActor{Kind: "config_key"}))
	merged := hostHistorySnapshot(f.ctx, t, f.database, f.host)
	require.Equal(t, int64(1), f.sightings(t).Total)

	replay, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	assert.True(t, replay.Replay)
	assert.Equal(t, result.CandidateID, replay.CandidateID)
	assert.Equal(t, merged, hostHistorySnapshot(f.ctx, t, f.database, f.host), "no duplicate sighting")
	assertCandidateRows(t, f.database, 1, 1)
}

// A failure at commit must leave neither the host, its device nor the
// candidate tables changed.
func TestRecordMACEnrichmentDeferredFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		table    string
		clearMAC bool
		mac      string
	}{
		"accepted": {"host_observations", true, macEnrichmentFill},
		"held":     {"host_address_candidate_observations", false, macConflictCandidate},
	} {
		t.Run(name, func(t *testing.T) {
			f, network := enrichmentFixture(t, tc.clearMAC)
			_, err := f.database.ExecContext(f.ctx, `CREATE FUNCTION fail_enrichment() RETURNS trigger
				LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'deferred failure'; END $$`)
			require.NoError(t, err)
			_, err = f.database.ExecContext(f.ctx, `CREATE CONSTRAINT TRIGGER fail_enrichment AFTER INSERT ON `+
				tc.table+` DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_enrichment()`)
			require.NoError(t, err)
			known := f.knownMACs(t)

			result, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), f.report(tc.mac))
			require.Error(t, err)
			assert.Equal(t, uuid.Nil, result.CandidateID)
			f.assertUntouched(t)
			assert.Equal(t, known, f.knownMACs(t))
			assertCandidateRows(t, f.database, 0, 0)
		})
	}
}
