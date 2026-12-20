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

// The custom vendor has no OUI source. Manual settings must survive a merge.
const mergeManualSQL = `UPDATE hosts SET custom_name='Front desk', vendor='Office supplies',
	os_family='linux', os_name='Printer OS', os_source='manual',
	device_type='printer', device_type_source='manual', tags=ARRAY['office'], notes='Toner low',
	status='down', first_seen='2026-01-01T00:00:00Z', last_seen='2026-11-01T00:00:00Z' WHERE id=$1`

func (f *macConflictFixture) reviewMerge(t *testing.T) HostAddressDecision {
	t.Helper()
	row := f.pending(t, 0, 1, 1)[0]
	require.Len(t, row.EvidenceVersion, 64)
	return HostAddressDecision{Action: decisionMerge, EvidenceVersion: row.EvidenceVersion}
}

// mergeSetup records two reports, the latest first, on a host with manual
// settings and its incumbent MAC known to the linked device.
func (f *macConflictFixture) mergeSetup(t *testing.T) (id uuid.UUID, latest, older MACConflictReport) {
	t.Helper()
	_, err := f.database.ExecContext(f.ctx, mergeManualSQL, f.host)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, "INSERT INTO device_known_macs(device_id, mac_address) VALUES ($1, $2)",
		f.device, macConflictIncumbent)
	require.NoError(t, err)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)

	latest = f.report(macConflictCandidate)
	id, err = f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	older = f.report(macConflictCandidate)
	older.ObserverName = "Lab agent"
	older.ObservedAt = latest.ObservedAt.Add(-time.Hour)
	again, err := f.repo.RecordMACConflict(f.ctx, older)
	require.NoError(t, err)
	require.Equal(t, id, again)
	return id, latest, older
}

// kept covers the identity and manual settings a merge must not touch.
func (f *macConflictFixture) kept(t *testing.T) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_object(
		'ip', host(ip_address), 'device', device_id, 'name', custom_name, 'vendor', vendor,
		'os', ARRAY[os_family, os_name, os_source], 'type', ARRAY[device_type, device_type_source],
		'tags', tags, 'notes', notes, 'status', status, 'first_seen', first_seen, 'last_seen', last_seen,
		'retired', retired_at)::text FROM hosts WHERE id=$1`, f.host))
	return snapshot
}

func (f *macConflictFixture) knownMACs(t *testing.T) []string {
	t.Helper()
	var macs []string
	require.NoError(t, f.database.SelectContext(f.ctx, &macs,
		"SELECT mac_address::text FROM device_known_macs WHERE device_id=$1 ORDER BY mac_address", f.device))
	return macs
}

func (f *macConflictFixture) hostMAC(t *testing.T) string {
	t.Helper()
	var mac string
	require.NoError(t, f.database.GetContext(f.ctx, &mac, "SELECT mac_address::text FROM hosts WHERE id=$1", f.host))
	return mac
}

func (f *macConflictFixture) sightings(t *testing.T) *HostObservationHistory {
	t.Helper()
	history, err := f.repo.GetHostObservations(f.ctx, f.host, 0, 10)
	require.NoError(t, err)
	return history
}

func TestHostAddressMergeAcceptsReports(t *testing.T) {
	f := newMACConflictFixture(t)
	id, latest, older := f.mergeSetup(t)
	kept := f.kept(t)
	decision := f.reviewMerge(t)
	actor := DecisionActor{Kind: "oidc", OIDCIssuer: "https://login.test", OIDCSubject: "reviewer"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))

	// Both reports are credited with their original run, observer, time and device.
	history := f.sightings(t)
	require.Equal(t, int64(2), history.Total)
	require.Len(t, history.Data, 2)
	for i, report := range []MACConflictReport{latest, older} {
		got := history.Data[i]
		assert.Equal(t, "enrichment", got.ObservationKind)
		assert.Equal(t, report.RunID, got.RunID)
		assert.Equal(t, "agent", got.ObserverKind)
		assert.Equal(t, report.ObserverID, got.ObserverID)
		assert.Equal(t, report.ObserverName, got.ObserverName)
		assert.True(t, report.ObservedAt.Equal(got.ObservedAt), "%s", got.ObservedAt)
		assert.Equal(t, macConflictIP, got.ObservedIP)
		assert.Equal(t, &report.MAC, got.ObservedMAC)
		assert.Equal(t, &f.device, got.DeviceIDAtObservation)
	}
	require.NotNil(t, history.LastObservedBy)
	assert.Equal(t, latest.RunID, history.LastObservedBy.RunID)
	assert.Equal(t, &latest.MAC, history.LastObservedBy.ObservedMAC)

	record := f.addressHistory(t, f.host, 0, 5, 1)[0]
	assert.Equal(t, id, record.CandidateID)
	assert.Equal(t, decisionMerge, record.Action)
	assert.Equal(t, latest.RunID, record.Report.RunID)
	f.pending(t, 0, 5, 0)

	var hosts int
	require.NoError(t, f.database.GetContext(f.ctx, &hosts, "SELECT count(*) FROM hosts"))
	assert.Equal(t, 2, hosts, "a merge never creates a host")
	assert.Equal(t, kept, f.kept(t))
	assert.Equal(t, macConflictCandidate, f.hostMAC(t))
	assert.Equal(t, []string{macConflictIncumbent, macConflictCandidate}, f.knownMACs(t))
}

func TestHostAddressMergeHistoricalMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	id, latest, _ := f.mergeSetup(t)
	decision := f.reviewMerge(t)
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))

	// Neither an edit to the original row nor a new occupant of the same
	// address can change what the observer reported.
	_, err := f.database.ExecContext(f.ctx, `UPDATE hosts SET mac_address=$2, retired_at=NOW() WHERE id=$1`,
		f.host, macConflictIncumbent)
	require.NoError(t, err)
	successor := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address, mac_address)
		VALUES ($1,'02:00:00:00:00:44') RETURNING id`, macConflictIP)
	history := f.sightings(t)
	require.Len(t, history.Data, 2)
	for _, row := range history.Data {
		assert.Equal(t, &latest.MAC, row.ObservedMAC)
	}
	require.NotNil(t, history.LastObservedBy)
	assert.Equal(t, &latest.MAC, history.LastObservedBy.ObservedMAC)
	current, err := f.repo.GetHostObservations(f.ctx, successor, 0, 1)
	require.NoError(t, err)
	assert.Empty(t, current.Data)
	assert.Nil(t, current.LastObservedBy)
}

func TestHostAddressMergeReplayMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	id, latest, older := f.mergeSetup(t)
	decision := f.reviewMerge(t)
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))

	// Simulate a legacy merge with no snapshot and a contradictory snapshot.
	_, err := f.database.ExecContext(f.ctx, `UPDATE host_observations
		SET observed_mac=CASE WHEN run_id=$2 THEN NULL ELSE $3::macaddr END WHERE host_id=$1`,
		f.host, latest.RunID, macConflictIncumbent)
	require.NoError(t, err)
	got, err := f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	assert.Equal(t, id, got)
	_, err = f.repo.RecordMACConflict(f.ctx, older)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	history := f.sightings(t)
	require.Len(t, history.Data, 2)
	assert.Nil(t, history.Data[0].ObservedMAC)
	require.NotNil(t, history.LastObservedBy)
	assert.Nil(t, history.LastObservedBy.ObservedMAC)
	require.NotNil(t, history.Data[1].ObservedMAC)
	assert.Equal(t, macConflictIncumbent, *history.Data[1].ObservedMAC)
}

func TestHostAddressMergeRetries(t *testing.T) {
	f := newMACConflictFixture(t)
	id, latest, older := f.mergeSetup(t)
	decision := f.reviewMerge(t)
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	audit, host, macs := f.addressAudit(t), hostHistorySnapshot(f.ctx, t, f.database, f.host), f.knownMACs(t)
	unchanged := func(name string) {
		t.Helper()
		assert.Equal(t, audit, f.addressAudit(t), name)
		assert.Equal(t, host, hostHistorySnapshot(f.ctx, t, f.database, f.host), name)
		assert.Equal(t, macs, f.knownMACs(t), name)
	}

	retry := DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString()}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, retry))
	unchanged("decision retry")

	// Delivery retries of accepted reports keep their candidate without a second sighting.
	for _, report := range []MACConflictReport{latest, older} {
		got, err := f.repo.RecordMACConflict(f.ctx, report)
		require.NoError(t, err)
		assert.Equal(t, id, got)
	}
	changed := latest
	changed.MAC = "02:00:00:00:00:44"
	moved := older
	moved.ObservedAt = older.ObservedAt.Add(time.Minute)
	for name, report := range map[string]MACConflictReport{"changed MAC": changed, "changed time": moved} {
		_, err := f.repo.RecordMACConflict(f.ctx, report)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}
	unchanged("report retries")
	f.pending(t, 0, 5, 0)

	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=NOW() WHERE id=$1", f.host)
	require.NoError(t, err)
	host = hostHistorySnapshot(f.ctx, t, f.database, f.host)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, retry))
	opposite := HostAddressDecision{Action: decisionSeparate, EvidenceVersion: decision.EvidenceVersion}
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, opposite, retry)
	assert.True(t, apierrors.IsConflict(err), "got %v", err)
	unchanged("after retirement")
}

// The old MAC is now the challenger: a fresh report for it is a new comparison.
func TestHostAddressMergeReverseComparison(t *testing.T) {
	f := newMACConflictFixture(t)
	id, _, _ := f.mergeSetup(t)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, f.reviewMerge(t),
		DecisionActor{Kind: "config_key"}))

	reverse, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictIncumbent))
	require.NoError(t, err)
	assert.NotEqual(t, id, reverse)
	row := f.pending(t, 0, 5, 1)[0]
	assert.Equal(t, reverse, row.ID)
	assert.Equal(t, macConflictCandidate, row.IncumbentMAC)
	assert.Equal(t, macConflictIncumbent, row.CandidateMAC)
	assert.False(t, row.IncumbentChanged)
	assert.Len(t, row.EvidenceVersion, 64)
	assert.Equal(t, int64(2), f.sightings(t).Total, "a held report is not a sighting")
}

func TestHostAddressMergeRollback(t *testing.T) {
	f := newMACConflictFixture(t)
	id, _, _ := f.mergeSetup(t)
	decision := f.reviewMerge(t)
	// A deferred trigger fails at commit, after every write of the merge.
	for _, ddl := range []string{
		`CREATE FUNCTION fail_merge() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'forced merge failure'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_merge AFTER INSERT ON host_address_decisions
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_merge()`,
	} {
		_, err := f.database.ExecContext(f.ctx, ddl)
		require.NoError(t, err)
	}
	actor := DecisionActor{Kind: "config_key"}
	require.Error(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	assert.Equal(t, "[]", f.addressAudit(t))
	f.assertUntouched(t)
	assert.Equal(t, []string{macConflictIncumbent}, f.knownMACs(t))
	assert.Zero(t, f.sightings(t).Total)
	assert.Equal(t, decision, f.reviewMerge(t), "the comparison is still pending")

	_, err := f.database.ExecContext(f.ctx, "DROP TRIGGER fail_merge ON host_address_decisions")
	require.NoError(t, err)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))
	assert.Equal(t, int64(2), f.sightings(t).Total)
}

func TestHostAddressMergeConcurrentSeparate(t *testing.T) {
	f := newMACConflictFixture(t)
	id, _, _ := f.mergeSetup(t)
	merge := f.reviewMerge(t)
	separate := HostAddressDecision{Action: decisionSeparate, EvidenceVersion: merge.EvidenceVersion}
	start := make(chan struct{})
	results := map[string]chan error{decisionMerge: make(chan error, 1), decisionSeparate: make(chan error, 1)}
	for _, decision := range []HostAddressDecision{merge, separate} {
		go func() {
			<-start
			results[decision.Action] <- f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision,
				DecisionActor{Kind: "config_key"})
		}()
	}
	close(start)
	errs := map[string]error{}
	for action, ch := range results {
		errs[action] = <-ch
	}

	var actions []string
	require.NoError(t, f.database.SelectContext(f.ctx, &actions, "SELECT action FROM host_address_decisions"))
	require.Len(t, actions, 1)
	winner := actions[0]
	for action, err := range errs {
		if action == winner {
			assert.NoError(t, err, action)
		} else {
			assert.True(t, apierrors.IsConflict(err), "%s: got %v", action, err)
		}
	}
	f.pending(t, 0, 5, 0)
	if winner == decisionMerge {
		assert.Equal(t, macConflictCandidate, f.hostMAC(t))
		assert.Equal(t, []string{macConflictIncumbent, macConflictCandidate}, f.knownMACs(t))
		assert.Equal(t, int64(2), f.sightings(t).Total)
		return
	}
	f.assertUntouched(t)
	assert.Equal(t, []string{macConflictIncumbent}, f.knownMACs(t))
	assert.Zero(t, f.sightings(t).Total)
}
