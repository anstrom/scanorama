//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

const (
	replaceSiblingIP = "192.0.2.160"
	replaceThirdMAC  = "02:00:00:00:00:55"
)

// replaceFixture is a macConflictFixture whose incumbent carries everything a
// replacement must leave behind, plus a sibling address of the same device.
type replaceFixture struct {
	*macConflictFixture
	sibling       uuid.UUID
	siblingBefore string
}

func newReplaceFixture(t *testing.T) *replaceFixture {
	t.Helper()
	f := newMACConflictFixture(t)
	_, err := f.database.ExecContext(f.ctx, mergeManualSQL, f.host)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx,
		"UPDATE hosts SET ignore_scanning=true, exclude_scheduled_scans=true WHERE id=$1", f.host)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, "INSERT INTO device_known_macs(device_id, mac_address) VALUES ($1, $2)",
		f.device, macConflictIncumbent)
	require.NoError(t, err)
	network := inventoryExec(t, f.database,
		"INSERT INTO networks (name, cidr) VALUES ('Replace lab', '192.0.2.0/24') RETURNING id")
	inventoryPort(t, f.database, inventoryJob(t, f.database, network), f.host, 631)
	_, err = f.database.ExecContext(f.ctx, `INSERT INTO host_observations (host_id, observed_ip,
		device_id_at_observation, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, $3, 'discovery', $4, `+serverObserverSQL+`, '2026-10-01T00:00:00Z')`,
		f.host, macConflictIP, f.device, uuid.New())
	require.NoError(t, err)
	sibling := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address, device_id, mac_address, tags)
		VALUES ($1, $2, '02:00:00:00:00:66', '{office}') RETURNING id`, replaceSiblingIP, f.device)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
	return &replaceFixture{
		macConflictFixture: f, sibling: sibling,
		siblingBefore: hostHistorySnapshot(f.ctx, t, f.database, sibling),
	}
}

// hold records two reports of the candidate MAC, the latest first.
func (f *replaceFixture) hold(t *testing.T) (id uuid.UUID, latest, older MACConflictReport) {
	t.Helper()
	latest = f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	older = f.report(macConflictCandidate)
	older.ObserverName = "Lab agent"
	older.ObservedAt = latest.ObservedAt.Add(-time.Hour)
	again, err := f.repo.RecordMACConflict(f.ctx, older)
	require.NoError(t, err)
	require.Equal(t, id, again)
	return id, latest, older
}

func reviewReplaceOn(t *testing.T, f *macConflictFixture, host uuid.UUID) HostAddressDecision {
	t.Helper()
	page, total, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	row := page[0]
	require.Len(t, row.EvidenceVersion, 64)
	require.True(t, row.ReplaceAvailable, "replacement offered")
	assert.Equal(t, oui.VendorFor(row.CandidateMAC), row.ReplaceVendor)
	return HostAddressDecision{Action: decisionReplace, EvidenceVersion: row.EvidenceVersion,
		ConfirmedMAC: row.CandidateMAC}
}

func (f *replaceFixture) reviewReplace(t *testing.T) HostAddressDecision {
	t.Helper()
	return reviewReplaceOn(t, f.macConflictFixture, f.host)
}

// retiredView is the incumbent's row and history without its end of occupancy.
func (f *replaceFixture) retiredView(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_object(
		'host', (SELECT to_jsonb(h) - 'retired_at' FROM hosts h WHERE h.id = $1),
		'status_events', (SELECT jsonb_agg(e ORDER BY e.id) FROM host_status_events e WHERE e.host_id = $1),
		'timeout_events', (SELECT jsonb_agg(e ORDER BY e.id) FROM host_timeout_events e WHERE e.host_id = $1),
		'observations', (SELECT jsonb_agg(o ORDER BY o.run_id) FROM host_observations o WHERE o.host_id = $1),
		'ports', (SELECT jsonb_agg(p.port ORDER BY p.port) FROM port_scans p WHERE p.host_id = $1),
		'held', (SELECT jsonb_agg(o ORDER BY o.run_id) FROM host_address_candidate_observations o
			WHERE o.host_id = $1)
	)::text`, id))
	return snapshot
}

// successorOf reads the replacement host recorded for a predecessor's decision.
func successorOf(t *testing.T, f *macConflictFixture, host uuid.UUID) (successor uuid.UUID, decided time.Time) {
	t.Helper()
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT replacement_host_id, decided_at
		FROM host_address_decisions WHERE host_id=$1 AND action='replace'`, host).Scan(&successor, &decided))
	return successor, decided
}

func (f *replaceFixture) hostCount(t *testing.T) int {
	t.Helper()
	return f.count(t, "SELECT count(*) FROM hosts")
}

func (f *replaceFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.database.GetContext(f.ctx, &n, query, args...))
	return n
}

func (f *replaceFixture) decide(decision HostAddressDecision, id uuid.UUID) error {
	return f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, DecisionActor{Kind: "config_key"})
}

// assertNotReplaced covers a rejected or rolled-back replacement.
func (f *replaceFixture) assertNotReplaced(t *testing.T, hosts int) {
	t.Helper()
	f.assertUntouched(t)
	assert.Equal(t, hosts, f.hostCount(t), "no successor")
	assert.Equal(t, f.siblingBefore, hostHistorySnapshot(f.ctx, t, f.database, f.sibling))
	assert.Equal(t, []string{macConflictIncumbent}, f.knownMACs(t))
	host, err := f.repo.GetHost(f.ctx, f.host)
	require.NoError(t, err)
	assert.Nil(t, host.RetiredAt)
	assert.Nil(t, host.CurrentHostID)
}

func TestHostAddressReplaceStartsNewOccupancy(t *testing.T) {
	f := newReplaceFixture(t)
	id, latest, older := f.hold(t)
	view, hosts := f.retiredView(t, f.host), f.hostCount(t)
	decision := f.reviewReplace(t)
	actor := DecisionActor{Kind: "oidc", OIDCIssuer: "https://login.test", OIDCSubject: "reviewer"}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, actor))

	successor, decided := successorOf(t, f.macConflictFixture, f.host)
	assert.NotEqual(t, f.host, successor)
	assert.Equal(t, hosts+1, f.hostCount(t))
	f.pending(t, 0, 5, 0)

	// The incumbent ends exactly when the successor begins, and keeps
	// its device, manual fields, ports, sightings and held reports.
	var retiredAt, firstSeen time.Time
	require.NoError(t, f.database.GetContext(f.ctx, &retiredAt, "SELECT retired_at FROM hosts WHERE id=$1", f.host))
	require.NoError(t, f.database.GetContext(f.ctx, &firstSeen,
		"SELECT first_seen FROM hosts WHERE id=$1", successor))
	assert.True(t, decided.Equal(retiredAt), "retired %s, decided %s", retiredAt, decided)
	assert.True(t, decided.Equal(firstSeen), "first seen %s, decided %s", firstSeen, decided)
	assert.Equal(t, view, f.retiredView(t, f.host))
	assert.Equal(t, f.siblingBefore, hostHistorySnapshot(f.ctx, t, f.database, f.sibling), "other address")
	assert.Equal(t, []string{macConflictIncumbent}, f.knownMACs(t), "the old device never learns the new MAC")

	old, err := f.repo.GetHost(f.ctx, f.host)
	require.NoError(t, err)
	require.NotNil(t, old.RetiredAt)
	assert.True(t, decided.Equal(*old.RetiredAt))
	assert.Equal(t, &successor, old.CurrentHostID)
	assert.Nil(t, old.PreviousHostID)
	assert.Equal(t, &f.device, old.DeviceID)
	assert.Equal(t, macConflictIncumbent, f.hostMAC(t))

	got, err := f.repo.GetHost(f.ctx, successor)
	require.NoError(t, err)
	assert.Equal(t, macConflictIP, got.IPAddress.String())
	require.NotNil(t, got.MACAddress)
	assert.Equal(t, macConflictCandidate, got.MACAddress.String())
	if vendor := oui.VendorFor(macConflictCandidate); vendor == "" {
		assert.Nil(t, got.Vendor, "the incumbent's custom vendor is not copied")
	} else {
		assert.Equal(t, &vendor, got.Vendor)
	}
	assert.Equal(t, "unknown", got.Status)
	assert.Nil(t, got.DeviceID)
	assert.Nil(t, got.RetiredAt)
	assert.Nil(t, got.CurrentHostID)
	assert.Equal(t, &f.host, got.PreviousHostID)
	assert.Nil(t, got.CustomName)
	assert.Nil(t, got.Notes)
	assert.Nil(t, got.OSFamily)
	assert.Nil(t, got.OSName)
	assert.Nil(t, got.OSSource)
	require.NotNil(t, got.DeviceTypeSource)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)
	require.NotNil(t, got.DeviceType)
	assert.NotEqual(t, "printer", *got.DeviceType)
	assert.Empty(t, got.Tags)
	assert.Empty(t, got.Ports)
	assert.True(t, got.IgnoreScanning, "safety exclusions carry over")
	assert.True(t, got.ExcludeScheduledScans, "safety exclusions carry over")

	// Held reports stay on the old record as evidence, never as sightings.
	assert.Zero(t, f.count(t, "SELECT count(*) FROM host_observations WHERE host_id=$1", successor))
	assert.Zero(t, f.count(t, "SELECT count(*) FROM host_address_candidate_observations WHERE host_id=$1",
		successor))
	assert.Zero(t, f.count(t, "SELECT count(*) FROM port_scans WHERE host_id=$1", successor))
	held := f.observations(t)
	require.Len(t, held, 2)
	assert.Equal(t, []uuid.UUID{older.RunID, latest.RunID}, []uuid.UUID{held[0].RunID, held[1].RunID})
	assert.Equal(t, int64(1), f.sightings(t).Total, "only the earlier discovery sighting")

	record := f.addressHistory(t, f.host, 0, 5, 1)[0]
	assert.Equal(t, id, record.CandidateID)
	assert.Equal(t, decisionReplace, record.Action)
	assert.Equal(t, &successor, record.ReplacementHostID)
	assert.Equal(t, latest.RunID, record.Report.RunID)
	assert.True(t, decided.Equal(record.DecidedAt))
	f.addressHistory(t, successor, 0, 5, 0)
}

func TestHostAddressReplaceRetries(t *testing.T) {
	f := newReplaceFixture(t)
	id, latest, older := f.hold(t)
	decision := f.reviewReplace(t)
	require.NoError(t, f.decide(decision, id))
	successor, _ := successorOf(t, f.macConflictFixture, f.host)
	audit, hosts := f.addressAudit(t), f.hostCount(t)
	old := hostHistorySnapshot(f.ctx, t, f.database, f.host)
	next := hostHistorySnapshot(f.ctx, t, f.database, successor)
	unchanged := func(name string) {
		t.Helper()
		assert.Equal(t, audit, f.addressAudit(t), name)
		assert.Equal(t, hosts, f.hostCount(t), name)
		assert.Equal(t, old, hostHistorySnapshot(f.ctx, t, f.database, f.host), name)
		assert.Equal(t, next, hostHistorySnapshot(f.ctx, t, f.database, successor), name)
		assert.Len(t, f.observations(t), 2, name)
	}

	retry := DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString()}
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision, retry))
	unchanged("exact retry")

	for name, changed := range map[string]HostAddressDecision{
		"wrong MAC": {
			Action: decisionReplace, EvidenceVersion: decision.EvidenceVersion, ConfirmedMAC: replaceThirdMAC,
		},
		"separate": {Action: decisionSeparate, EvidenceVersion: decision.EvidenceVersion},
		"merge":    {Action: decisionMerge, EvidenceVersion: decision.EvidenceVersion},
		"stale":    {Action: decisionReplace, EvidenceVersion: "different", ConfirmedMAC: decision.ConfirmedMAC},
	} {
		err := f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, changed, retry)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}
	unchanged("conflicting decisions")

	// Delivery retries of held reports must not reach either record.
	for _, report := range []MACConflictReport{latest, older} {
		replayed, err := f.repo.RecordMACConflict(f.ctx, report)
		require.NoError(t, err)
		assert.Equal(t, id, replayed)
	}
	unchanged("report retries")
}

func TestHostAddressReplaceStaleEvidence(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	decision := f.reviewReplace(t)
	hosts := f.hostCount(t)

	// A later report changes the comparison shown to the reviewer.
	later := f.report(macConflictCandidate)
	later.ObservedAt = later.ObservedAt.Add(time.Hour)
	_, err := f.repo.RecordMACConflict(f.ctx, later)
	require.NoError(t, err)
	assert.True(t, apierrors.IsConflict(f.decide(decision, id)), "stale after a new report")
	assert.Equal(t, "[]", f.addressAudit(t))
	f.assertNotReplaced(t, hosts)

	fresh := f.reviewReplace(t)
	assert.NotEqual(t, decision.EvidenceVersion, fresh.EvidenceVersion)

	// A concurrent edit to the incumbent's MAC also stales the review.
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address='02:00:00:00:00:12' WHERE id=$1", f.host)
	require.NoError(t, err)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
	assert.True(t, apierrors.IsConflict(f.decide(fresh, id)), "stale after an incumbent edit")
	assert.Equal(t, "[]", f.addressAudit(t))
	f.assertUntouched(t)
	assert.Equal(t, hosts, f.hostCount(t))
}

func TestHostAddressReplaceRollback(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	decision := f.reviewReplace(t)
	hosts := f.hostCount(t)
	// A deferred trigger fails at commit, after every write of the replacement.
	for _, ddl := range []string{
		`CREATE FUNCTION fail_replace() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'forced replace failure'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_replace AFTER INSERT ON host_address_decisions
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_replace()`,
	} {
		_, err := f.database.ExecContext(f.ctx, ddl)
		require.NoError(t, err)
	}
	require.Error(t, f.decide(decision, id))
	assert.Equal(t, "[]", f.addressAudit(t))
	f.assertNotReplaced(t, hosts)
	assert.Len(t, f.observations(t), 2)
	assert.Equal(t, decision, f.reviewReplace(t), "the comparison is still pending")

	_, err := f.database.ExecContext(f.ctx, "DROP TRIGGER fail_replace ON host_address_decisions")
	require.NoError(t, err)
	require.NoError(t, f.decide(decision, id))
	assert.Equal(t, hosts+1, f.hostCount(t))
}

func TestHostAddressReplaceConcurrentSeparate(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	replace := f.reviewReplace(t)
	separate := HostAddressDecision{Action: decisionSeparate, EvidenceVersion: replace.EvidenceVersion}
	hosts := f.hostCount(t)
	start := make(chan struct{})
	results := map[string]chan error{decisionReplace: make(chan error, 1), decisionSeparate: make(chan error, 1)}
	for _, decision := range []HostAddressDecision{replace, separate} {
		go func() {
			<-start
			results[decision.Action] <- f.decide(decision, id)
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
	if winner == decisionReplace {
		assert.Equal(t, hosts+1, f.hostCount(t))
		return
	}
	f.assertNotReplaced(t, hosts)
}

// Identical concurrent requests succeed as retries and start one occupancy.
func TestHostAddressReplaceConcurrentRetries(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	decision := f.reviewReplace(t)
	hosts := f.hostCount(t)
	const callers = 4
	start := make(chan struct{})
	errs := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			errs <- f.decide(decision, id)
		}()
	}
	close(start)
	for range callers {
		assert.NoError(t, <-errs)
	}
	assert.Equal(t, hosts+1, f.hostCount(t))
	assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM host_address_decisions"))
	assert.Equal(t, 1, f.count(t,
		"SELECT count(*) FROM hosts WHERE ip_address=$1 AND retired_at IS NULL", macConflictIP))
}

// A successor can itself be replaced. Each record links one step back, and
// every historical record resolves to the latest occupant.
func TestHostAddressReplaceChain(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	require.NoError(t, f.decide(f.reviewReplace(t), id))
	second, firstHandover := successorOf(t, f.macConflictFixture, f.host)

	// The successor learns a device of its own before the next handover.
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Scanner') RETURNING id")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$2 WHERE id=$1", second, device)
	require.NoError(t, err)
	report := f.report(replaceThirdMAC)
	report.HostID = second
	report.ObservedAt = firstHandover.Add(time.Hour)
	next, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	decision := reviewReplaceOn(t, f.macConflictFixture, second)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, second, next, decision,
		DecisionActor{Kind: "config_key"}))
	third, secondHandover := successorOf(t, f.macConflictFixture, second)
	assert.True(t, secondHandover.After(firstHandover))

	assert.Equal(t, 1, f.count(t,
		"SELECT count(*) FROM hosts WHERE ip_address=$1 AND retired_at IS NULL", macConflictIP))
	for _, want := range []struct {
		id, current, previous *uuid.UUID
		device                *uuid.UUID
	}{
		{&f.host, &third, nil, &f.device},
		{&second, &third, &f.host, &device},
		{&third, nil, &second, nil},
	} {
		got, err := f.repo.GetHost(f.ctx, *want.id)
		require.NoError(t, err)
		assert.Equal(t, want.current, got.CurrentHostID, "%s current", *want.id)
		assert.Equal(t, want.previous, got.PreviousHostID, "%s previous", *want.id)
		assert.Equal(t, want.device, got.DeviceID, "%s device", *want.id)
	}
	var retired time.Time
	require.NoError(t, f.database.GetContext(f.ctx, &retired, "SELECT retired_at FROM hosts WHERE id=$1", second))
	assert.True(t, secondHandover.Equal(retired))
	first := f.addressHistory(t, f.host, 0, 5, 1)[0]
	assert.Equal(t, &second, first.ReplacementHostID)
	record := f.addressHistory(t, second, 0, 5, 1)[0]
	assert.Equal(t, &third, record.ReplacementHostID)
	assert.Equal(t, &device, record.IncumbentDeviceID)
	assert.Equal(t, report.RunID, record.Report.RunID)

	// Retrying the first handover after the second still replays.
	require.NoError(t, f.decide(HostAddressDecision{Action: decisionReplace,
		EvidenceVersion: f.firstVersion(t, id), ConfirmedMAC: macConflictCandidate}, id))
	assert.Equal(t, 2, f.count(t, "SELECT count(*) FROM host_address_decisions"))
}

func (f *replaceFixture) firstVersion(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var version string
	require.NoError(t, f.database.GetContext(f.ctx, &version,
		"SELECT basis_version FROM host_address_decisions WHERE host_id=$1 AND candidate_id=$2", f.host, id))
	return version
}

func TestHostAddressReplaceConfirmation(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	decision := f.reviewReplace(t)
	decision.ConfirmedMAC = macConflictIncumbent
	hosts := f.hostCount(t)
	require.True(t, apierrors.IsConflict(f.decide(decision, id)))
	f.assertNotReplaced(t, hosts)
	require.Equal(t, "[]", f.addressAudit(t))
}

func TestHostAddressReplaceDeviceClaims(t *testing.T) {
	for _, tc := range []struct {
		name              string
		known, sameDevice bool
	}{
		{"own known MAC", true, true},
		{"another known MAC", true, false},
		{"own linked address", false, true},
		{"another linked address", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReplaceFixture(t)
			id, _, _ := f.hold(t)
			stale := f.reviewReplace(t)
			device := f.device
			if !tc.sameDevice {
				device = inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
			}
			var err error
			if tc.known {
				err = NewDeviceRepository(f.database).UpsertKnownMAC(f.ctx, device, macConflictCandidate)
			} else {
				_, err = f.database.ExecContext(f.ctx,
					"UPDATE hosts SET device_id=$1, mac_address=$2 WHERE id=$3", device, macConflictCandidate, f.other)
			}
			require.NoError(t, err)
			row := f.pending(t, 0, 1, 1)[0]
			require.False(t, row.ReplaceAvailable)
			assert.Empty(t, row.ReplaceVendor)
			assert.Equal(t, tc.sameDevice, row.MergeAvailable)
			require.NotEmpty(t, row.EvidenceVersion)
			require.NotEqual(t, stale.EvidenceVersion, row.EvidenceVersion)
			require.True(t, apierrors.IsConflict(f.decide(stale, id)))
			current := stale
			current.EvidenceVersion = row.EvidenceVersion
			require.True(t, apierrors.IsConflict(f.decide(current, id)))
			f.assertUntouched(t)
			require.Equal(t, "[]", f.addressAudit(t))
		})
	}
}
