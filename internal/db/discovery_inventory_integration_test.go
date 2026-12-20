//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	discoveryInventoryCIDR  = "198.51.100.0/24"
	discoveryInventoryIP    = "198.51.100.10"
	discoveryInventoryNewIP = "198.51.100.11"
	discoveryInventoryMAC   = "02:00:00:00:01:11"
	discoveryInventoryOther = "02:00:00:00:01:22"
)

// discoveryInventoryFixture is a fully migrated scratch database with one
// registered network and no hosts.
type discoveryInventoryFixture struct {
	ctx      context.Context
	database *DB
	repo     *HostRepository
	network  uuid.UUID
}

func newDiscoveryInventoryFixture(t *testing.T) *discoveryInventoryFixture {
	t.Helper()
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	return &discoveryInventoryFixture{
		ctx: ctx, database: database, repo: NewHostRepository(database),
		network: insertDiscoveryTestNetwork(ctx, t, database, "inventory", discoveryInventoryCIDR),
	}
}

// startRun starts a discovery job on the network. Only one may run at a time.
func (f *discoveryInventoryFixture) startRun(t *testing.T) uuid.UUID {
	t.Helper()
	return inventoryExec(t, f.database, `INSERT INTO discovery_jobs (network, method, status, started_at, network_id)
		VALUES ($1, 'ping', 'running', now(), $2) RETURNING id`, discoveryInventoryCIDR, f.network)
}

func (f *discoveryInventoryFixture) finishRun(t *testing.T, run uuid.UUID) {
	t.Helper()
	_, err := f.database.ExecContext(f.ctx,
		"UPDATE discovery_jobs SET status='completed', completed_at=now() WHERE id=$1", run)
	require.NoError(t, err)
}

// now reads the database clock, so a report always falls after its run started.
func (f *discoveryInventoryFixture) now(t *testing.T) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, f.database.GetContext(f.ctx, &now, "SELECT clock_timestamp()"))
	return now.UTC()
}

func (f *discoveryInventoryFixture) report(t *testing.T, run uuid.UUID, ip, mac string) DiscoveryInventoryReport {
	t.Helper()
	return DiscoveryInventoryReport{
		NetworkID: f.network, RunID: run, ObserverID: uuid.New(), ObserverName: "Site agent",
		ObservedIP: ip, MAC: mac, ObservedAt: f.now(t),
	}
}

func (f *discoveryInventoryFixture) record(t *testing.T, report DiscoveryInventoryReport) DiscoveryInventoryResult {
	t.Helper()
	result, err := f.repo.RecordDiscoveryInventory(f.ctx, report)
	require.NoError(t, err)
	return result
}

// hosts lists every host row, current or retired, by address.
func (f *discoveryInventoryFixture) hosts(t *testing.T) []string {
	t.Helper()
	var rows []string
	require.NoError(t, f.database.SelectContext(f.ctx, &rows, `SELECT host(ip_address) || ' ' ||
			COALESCE(mac_address::text, '-') || ' ' || (retired_at IS NULL)::text
		FROM hosts ORDER BY ip_address, id`))
	return rows
}

func (f *discoveryInventoryFixture) sightings(t *testing.T, host uuid.UUID) *HostObservationHistory {
	t.Helper()
	history, err := f.repo.GetHostObservations(f.ctx, host, 0, 10)
	require.NoError(t, err)
	return history
}

type discoveryReceiptRow struct {
	HostID    uuid.UUID     `db:"host_id"`
	Outcome   string        `db:"outcome"`
	Candidate uuid.NullUUID `db:"candidate_id"`
}

func (f *discoveryInventoryFixture) receipts(t *testing.T, run uuid.UUID) []discoveryReceiptRow {
	t.Helper()
	var rows []discoveryReceiptRow
	require.NoError(t, f.database.SelectContext(f.ctx, &rows, `SELECT host_id, outcome, candidate_id
		FROM discovery_inventory_receipts WHERE run_id=$1 ORDER BY observed_ip`, run))
	return rows
}

// assertDiscoverySighting checks one accepted discovery sighting credited to report.
func assertDiscoverySighting(t *testing.T, report DiscoveryInventoryReport, got HostObservation, mac *string) {
	t.Helper()
	assert.Equal(t, "discovery", got.ObservationKind)
	assert.Equal(t, report.RunID, got.RunID)
	assert.Equal(t, report.ObserverID, got.ObserverID)
	assert.Equal(t, report.ObserverName, got.ObserverName)
	assert.True(t, report.ObservedAt.Equal(got.ObservedAt), "wrong observation time")
	assert.Equal(t, report.ObservedIP, got.ObservedIP)
	assert.Equal(t, mac, got.ObservedMAC)
}

// assertDiscoveryConflicts checks that each changed retry is refused.
func (f *discoveryInventoryFixture) assertConflicts(t *testing.T, report DiscoveryInventoryReport) {
	t.Helper()
	changedTime := report
	changedTime.ObservedAt = report.ObservedAt.Add(-time.Microsecond)
	changedObserver := report
	changedObserver.ObserverID = uuid.New()
	changedMAC := report
	changedMAC.MAC = "02:00:00:00:01:99"
	for name, retry := range map[string]*DiscoveryInventoryReport{
		"changed time": &changedTime, "changed observer": &changedObserver, "changed MAC": &changedMAC,
	} {
		_, err := f.repo.RecordDiscoveryInventory(f.ctx, *retry)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}
}

func TestRecordDiscoveryInventoryCreatesHost(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	run := f.startRun(t)
	report := f.report(t, run, discoveryInventoryIP, discoveryInventoryMAC)

	result := f.record(t, report)
	require.NotEqual(t, uuid.Nil, result.HostID)
	assert.Equal(t, "created", result.Outcome)
	assert.Equal(t, uuid.Nil, result.CandidateID)
	assert.False(t, result.Replay)
	assert.Equal(t, []string{discoveryInventoryIP + " " + discoveryInventoryMAC + " true"}, f.hosts(t))

	history := f.sightings(t, result.HostID)
	require.Equal(t, int64(1), history.Total)
	mac := discoveryInventoryMAC
	assertDiscoverySighting(t, report, history.Data[0], &mac)
	require.NotNil(t, history.FirstDiscoveredBy, "the creating sighting claims the origin")
	assert.Equal(t, run, history.FirstDiscoveredBy.RunID)
	assert.Equal(t, []discoveryReceiptRow{{HostID: result.HostID, Outcome: "created"}}, f.receipts(t, run))
	created := hostHistorySnapshot(f.ctx, t, f.database, result.HostID)

	respelled := report
	respelled.MAC = "02-00-00-00-01-11"
	shifted := report
	shifted.ObservedAt = report.ObservedAt.In(time.FixedZone("UTC+2", 2*60*60))
	renamed := report
	renamed.ObserverName = "Renamed agent"
	for name, retry := range map[string]*DiscoveryInventoryReport{
		"exact": &report, "equivalent MAC spelling": &respelled, "same instant in another zone": &shifted,
		"renamed observer": &renamed,
	} {
		replay, err := f.repo.RecordDiscoveryInventory(f.ctx, *retry)
		require.NoError(t, err, name)
		assert.True(t, replay.Replay, name)
		assert.Equal(t, result.HostID, replay.HostID, name)
		assert.Equal(t, "created", replay.Outcome, name)
		assert.Equal(t, uuid.Nil, replay.CandidateID, name)
	}
	f.assertConflicts(t, report)

	assert.Len(t, f.hosts(t), 1, "no duplicate host")
	assert.Equal(t, created, hostHistorySnapshot(f.ctx, t, f.database, result.HostID),
		"retries keep the original sighting and observer name")
}

// A second run by another observer updates the existing host in place and
// adds a host at an unseen address, which may have no MAC.
func TestRecordDiscoveryInventorySecondObserverUpdates(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	first := f.startRun(t)
	original := f.report(t, first, discoveryInventoryIP, discoveryInventoryMAC)
	host := f.record(t, original).HostID
	f.finishRun(t, first)

	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$2 WHERE id=$1", host, device)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, mergeManualSQL, host)
	require.NoError(t, err)
	kept := f.keptFields(t, host)

	second := f.startRun(t)
	known := f.report(t, second, discoveryInventoryIP, discoveryInventoryMAC)
	known.ObserverName = "Lab agent"
	updated := f.record(t, known)
	assert.Equal(t, DiscoveryInventoryResult{HostID: host, Outcome: "updated"}, updated)

	unseen := f.report(t, second, discoveryInventoryNewIP, "")
	unseen.ObserverID, unseen.ObserverName = known.ObserverID, known.ObserverName
	added := f.record(t, unseen)
	assert.Equal(t, "created", added.Outcome)
	assert.NotEqual(t, host, added.HostID)
	assert.False(t, added.Replay)

	assert.Equal(t, []string{
		discoveryInventoryIP + " " + discoveryInventoryMAC + " true",
		discoveryInventoryNewIP + " - true",
	}, f.hosts(t))
	assert.Equal(t, kept, f.keptFields(t, host), "manual settings and device link are kept")

	history := f.sightings(t, host)
	require.Equal(t, int64(2), history.Total)
	mac := discoveryInventoryMAC
	require.NotNil(t, history.LastObservedBy)
	assertDiscoverySighting(t, known, *history.LastObservedBy, &mac)
	assert.Equal(t, &device, history.LastObservedBy.DeviceIDAtObservation)
	require.NotNil(t, history.FirstDiscoveredBy)
	assert.Equal(t, first, history.FirstDiscoveredBy.RunID, "the origin stays with the first run")
	assert.Equal(t, original.ObserverID, history.FirstDiscoveredBy.ObserverID)

	fresh, err := f.repo.GetHost(f.ctx, added.HostID)
	require.NoError(t, err)
	assert.Equal(t, 20, fresh.KnowledgeScore, "a recent sighting counts even without a MAC")
	addedHistory := f.sightings(t, added.HostID)
	require.Equal(t, int64(1), addedHistory.Total)
	assertDiscoverySighting(t, unseen, addedHistory.Data[0], nil)
	assert.Equal(t, []discoveryReceiptRow{
		{HostID: host, Outcome: "updated"}, {HostID: added.HostID, Outcome: "created"},
	}, f.receipts(t, second))
}

// keptFields covers identity and manual settings. A sighting may
// refresh status and last_seen, so those are left out.
func (f *discoveryInventoryFixture) keptFields(t *testing.T, host uuid.UUID) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_object(
		'ip', host(ip_address), 'mac', mac_address, 'device', device_id, 'name', custom_name, 'vendor', vendor,
		'os', ARRAY[os_family, os_name, os_source], 'type', ARRAY[device_type, device_type_source],
		'tags', tags, 'notes', notes, 'first_seen', first_seen, 'retired', retired_at)::text
		FROM hosts WHERE id=$1`, host))
	return snapshot
}

func TestRecordDiscoveryInventoryHoldsDifferingMAC(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	first := f.startRun(t)
	host := f.record(t, f.report(t, first, discoveryInventoryIP, discoveryInventoryMAC)).HostID
	f.finishRun(t, first)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)

	second := f.startRun(t)
	report := f.report(t, second, discoveryInventoryIP, discoveryInventoryOther)
	held := f.record(t, report)
	assert.Equal(t, host, held.HostID)
	assert.Equal(t, "held", held.Outcome)
	require.NotEqual(t, uuid.Nil, held.CandidateID)
	assert.False(t, held.Replay)

	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host), "the incumbent is untouched")
	assert.Len(t, f.hosts(t), 1)
	assertCandidateRows(t, f.database, 1, 1)
	var comparison struct {
		Incumbent string    `db:"incumbent_mac"`
		Candidate string    `db:"candidate_mac"`
		Kind      string    `db:"observation_kind"`
		RunID     uuid.UUID `db:"run_id"`
	}
	require.NoError(t, f.database.GetContext(f.ctx, &comparison, `SELECT
			c.incumbent_evidence->>'mac' AS incumbent_mac, c.candidate_evidence->>'mac' AS candidate_mac,
			o.observation_kind, o.run_id
		FROM host_address_candidates c
		JOIN host_address_candidate_observations o ON o.host_id=c.host_id AND o.candidate_id=c.id
		WHERE c.host_id=$1 AND c.id=$2`, host, held.CandidateID))
	assert.Equal(t, discoveryInventoryMAC, comparison.Incumbent)
	assert.Equal(t, discoveryInventoryOther, comparison.Candidate)
	assert.Equal(t, "discovery", comparison.Kind)
	assert.Equal(t, second, comparison.RunID)
	assert.Equal(t, []discoveryReceiptRow{{
		HostID: host, Outcome: "held", Candidate: uuid.NullUUID{UUID: held.CandidateID, Valid: true},
	}}, f.receipts(t, second))

	replay := f.record(t, report)
	assert.Equal(t, DiscoveryInventoryResult{
		HostID: host, CandidateID: held.CandidateID, Outcome: "held", Replay: true,
	}, replay)
	assertCandidateRows(t, f.database, 1, 1)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
}

// The original result survives the end of the run, the retirement of its
// host, another device at the address and the deletion of the host.
func TestRecordDiscoveryInventoryRetryAfterAddressReuse(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	run := f.startRun(t)
	report := f.report(t, run, discoveryInventoryIP, discoveryInventoryMAC)
	original := f.record(t, report).HostID
	want := DiscoveryInventoryResult{HostID: original, Outcome: "created", Replay: true}

	f.finishRun(t, run)
	assert.Equal(t, want, f.record(t, report), "after the run completed")

	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", original)
	require.NoError(t, err)
	successor := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address, mac_address)
		VALUES ($1, $2) RETURNING id`, discoveryInventoryIP, discoveryInventoryOther)
	retired := hostHistorySnapshot(f.ctx, t, f.database, original)
	current := hostHistorySnapshot(f.ctx, t, f.database, successor)
	assert.Equal(t, want, f.record(t, report), "after address reuse")
	assert.Equal(t, retired, hostHistorySnapshot(f.ctx, t, f.database, original))
	assert.Equal(t, current, hostHistorySnapshot(f.ctx, t, f.database, successor), "the new occupant is untouched")

	_, err = f.database.ExecContext(f.ctx, "DELETE FROM hosts WHERE id=$1", original)
	require.NoError(t, err)
	hosts := f.hosts(t)
	assert.Equal(t, want, f.record(t, report), "after deletion")
	assert.Equal(t, hosts, f.hosts(t), "a retry cannot recreate the deleted host")
	assert.Equal(t, current, hostHistorySnapshot(f.ctx, t, f.database, successor))
	f.assertConflicts(t, report)
}

// A failure at commit must leave no inventory change and no receipt.
func TestRecordDiscoveryInventoryDeferredFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		existing bool
		mac      string
	}{
		"created": {false, discoveryInventoryMAC},
		"updated": {true, discoveryInventoryMAC},
		"held":    {true, discoveryInventoryOther},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscoveryInventoryFixture(t)
			if tc.existing {
				first := f.startRun(t)
				f.record(t, f.report(t, first, discoveryInventoryIP, discoveryInventoryMAC))
				f.finishRun(t, first)
			}
			_, err := f.database.ExecContext(f.ctx, `CREATE FUNCTION fail_receipt() RETURNS trigger
				LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'deferred failure'; END $$`)
			require.NoError(t, err)
			_, err = f.database.ExecContext(f.ctx, `CREATE CONSTRAINT TRIGGER fail_receipt
				AFTER INSERT ON discovery_inventory_receipts DEFERRABLE INITIALLY DEFERRED
				FOR EACH ROW EXECUTE FUNCTION fail_receipt()`)
			require.NoError(t, err)
			hosts := f.hosts(t)
			var before []string
			require.NoError(t, f.database.SelectContext(f.ctx, &before, "SELECT id::text FROM hosts ORDER BY id"))
			snapshots := make(map[string]string, len(before))
			for _, id := range before {
				snapshots[id] = hostHistorySnapshot(f.ctx, t, f.database, uuid.MustParse(id))
			}

			run := f.startRun(t)
			_, err = f.repo.RecordDiscoveryInventory(f.ctx, f.report(t, run, discoveryInventoryIP, tc.mac))
			require.Error(t, err)
			assert.Equal(t, hosts, f.hosts(t))
			for id, snapshot := range snapshots {
				assert.Equal(t, snapshot, hostHistorySnapshot(f.ctx, t, f.database, uuid.MustParse(id)))
			}
			assertCandidateRows(t, f.database, 0, 0)
			assert.Empty(t, f.receipts(t, run))
		})
	}
}
