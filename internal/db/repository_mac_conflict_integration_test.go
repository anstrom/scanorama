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
	macConflictIP        = "192.0.2.150"
	macConflictOtherIP   = "192.0.2.151"
	macConflictIncumbent = "02:00:00:00:00:11"
	macConflictCandidate = "02:00:00:00:00:22"
)

// macConflictFixture is a scratch inventory with one host that has a device
// and a MAC at macConflictIP, plus a second host at macConflictOtherIP.
type macConflictFixture struct {
	ctx      context.Context
	database *DB
	repo     *HostRepository
	host     uuid.UUID
	other    uuid.UUID
	device   uuid.UUID
	before   string
}

func newMACConflictFixture(t *testing.T) *macConflictFixture {
	t.Helper()
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	host := inventoryExec(t, database, `INSERT INTO hosts(ip_address, device_id, mac_address)
		VALUES ($1, $2, $3) RETURNING id`, macConflictIP, device, macConflictIncumbent)
	other := inventoryExec(t, database, `INSERT INTO hosts(ip_address, mac_address)
		VALUES ($1, '02:00:00:00:00:33') RETURNING id`, macConflictOtherIP)
	return &macConflictFixture{
		ctx: ctx, database: database, repo: NewHostRepository(database),
		host: host, other: other, device: device,
		before: hostHistorySnapshot(ctx, t, database, host),
	}
}

func (f *macConflictFixture) report(mac string) MACConflictReport {
	return MACConflictReport{
		HostID: f.host, RunID: uuid.New(), ObserverID: uuid.New(),
		ObservedIP: macConflictIP, MAC: mac, ObserverName: "Office agent",
		ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
}

// assertUntouched checks that holding a conflict never writes the incumbent.
func (f *macConflictFixture) assertUntouched(t *testing.T) {
	t.Helper()
	assert.Equal(t, f.before, hostHistorySnapshot(f.ctx, t, f.database, f.host))
}

type macCandidateRow struct {
	ID             uuid.UUID `db:"id"`
	Key            string    `db:"evidence_key"`
	DeviceID       uuid.UUID `db:"incumbent_device_id"`
	IncumbentMAC   string    `db:"incumbent_mac"`
	CandidateMAC   string    `db:"candidate_mac"`
	IncumbentCount int       `db:"incumbent_keys"`
	CandidateCount int       `db:"candidate_keys"`
}

func (f *macConflictFixture) candidates(t *testing.T) []macCandidateRow {
	t.Helper()
	var rows []macCandidateRow
	require.NoError(t, f.database.SelectContext(f.ctx, &rows, `SELECT id, evidence_key, incumbent_device_id,
			incumbent_evidence->>'mac' AS incumbent_mac, candidate_evidence->>'mac' AS candidate_mac,
			(SELECT count(*) FROM jsonb_object_keys(incumbent_evidence)) AS incumbent_keys,
			(SELECT count(*) FROM jsonb_object_keys(candidate_evidence)) AS candidate_keys
		FROM host_address_candidates WHERE host_id = $1 ORDER BY recorded_at, id`, f.host))
	return rows
}

type macObservationRow struct {
	CandidateID  uuid.UUID `db:"candidate_id"`
	Kind         string    `db:"observation_kind"`
	RunID        uuid.UUID `db:"run_id"`
	ObserverKind string    `db:"observer_kind"`
	ObserverID   uuid.UUID `db:"observer_id"`
	ObserverName string    `db:"observer_name"`
	ObservedAt   time.Time `db:"observed_at"`
}

func (f *macConflictFixture) observations(t *testing.T) []macObservationRow {
	t.Helper()
	var rows []macObservationRow
	require.NoError(t, f.database.SelectContext(f.ctx, &rows, `SELECT candidate_id, observation_kind, run_id,
			observer_kind, observer_id, observer_name, observed_at
		FROM host_address_candidate_observations WHERE host_id = $1 ORDER BY observed_at, run_id`, f.host))
	return rows
}

func TestRecordMACConflictHoldsEvidence(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)

	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, id)

	candidates := f.candidates(t)
	require.Len(t, candidates, 1)
	c := candidates[0]
	assert.Equal(t, id, c.ID)
	assert.NotEmpty(t, c.Key)
	assert.Equal(t, f.device, c.DeviceID, "the device linked at recording time is kept")
	assert.Equal(t, macConflictIncumbent, c.IncumbentMAC)
	assert.Equal(t, macConflictCandidate, c.CandidateMAC)
	assert.Equal(t, 1, c.IncumbentCount, "MAC-only evidence")
	assert.Equal(t, 1, c.CandidateCount, "MAC-only evidence")

	observations := f.observations(t)
	require.Len(t, observations, 1)
	o := observations[0]
	assert.Equal(t, id, o.CandidateID)
	assert.Equal(t, "enrichment", o.Kind)
	assert.Equal(t, report.RunID, o.RunID)
	assert.Equal(t, "agent", o.ObserverKind)
	assert.Equal(t, report.ObserverID, o.ObserverID)
	assert.Equal(t, report.ObserverName, o.ObserverName)
	assert.True(t, report.ObservedAt.Equal(o.ObservedAt))
	f.assertUntouched(t)
}

func TestRecordMACConflictCanonicalMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address = $2 WHERE id = $1",
		f.host, "02-00-00-00-00-AB")
	require.NoError(t, err)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)

	_, err = f.repo.RecordMACConflict(f.ctx, f.report("02-00-00-00-00-CD"))
	require.NoError(t, err)
	candidates := f.candidates(t)
	require.Len(t, candidates, 1)
	assert.Equal(t, "02:00:00:00:00:ab", candidates[0].IncumbentMAC)
	assert.Equal(t, "02:00:00:00:00:cd", candidates[0].CandidateMAC)
	f.assertUntouched(t)
}

func TestRecordMACConflictSameRunRetry(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)

	exact := report
	respelled := report
	respelled.MAC = "02-00-00-00-00-22"
	shifted := report
	shifted.ObservedAt = report.ObservedAt.In(time.FixedZone("UTC+2", 2*60*60))
	for name, retry := range map[string]MACConflictReport{
		"exact": exact, "equivalent MAC spelling": respelled, "same instant in another zone": shifted,
	} {
		got, err := f.repo.RecordMACConflict(f.ctx, retry)
		require.NoError(t, err, name)
		assert.Equal(t, id, got, name)
	}

	changedMAC := report
	changedMAC.MAC = "02:00:00:00:00:44"
	changedObserver := report
	changedObserver.ObserverID = uuid.New()
	changedTime := report
	changedTime.ObservedAt = report.ObservedAt.Add(time.Minute)
	for name, retry := range map[string]MACConflictReport{
		"changed MAC": changedMAC, "changed observer": changedObserver, "changed time": changedTime,
	} {
		_, err := f.repo.RecordMACConflict(f.ctx, retry)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}

	assert.Len(t, f.candidates(t), 1)
	assert.Len(t, f.observations(t), 1)
	f.assertUntouched(t)
}

func TestRecordMACConflictLaterRuns(t *testing.T) {
	f := newMACConflictFixture(t)
	first, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)

	second := f.report("02-00-00-00-00-22") // same normalized pair
	second.ObserverName = "Lab agent"
	second.ObservedAt = second.ObservedAt.Add(time.Hour)
	got, err := f.repo.RecordMACConflict(f.ctx, second)
	require.NoError(t, err)
	assert.Equal(t, first, got, "the same pair keeps one candidate")

	other, err := f.repo.RecordMACConflict(f.ctx, f.report("02:00:00:00:00:44"))
	require.NoError(t, err)
	assert.NotEqual(t, first, other, "a different incoming MAC is a new candidate")

	assert.Len(t, f.candidates(t), 2)
	byCandidate := map[uuid.UUID]int{}
	for _, o := range f.observations(t) {
		byCandidate[o.CandidateID]++
	}
	assert.Equal(t, map[uuid.UUID]int{first: 2, other: 1}, byCandidate)
	f.assertUntouched(t)
}

func TestRecordMACConflictRejectsNonConflicts(t *testing.T) {
	f := newMACConflictFixture(t)
	noMAC := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.152') RETURNING id")

	wrongIP := f.report(macConflictCandidate)
	wrongIP.ObservedIP = macConflictOtherIP
	otherHost := f.report(macConflictCandidate)
	otherHost.HostID = f.other
	missingMAC := f.report(macConflictCandidate)
	missingMAC.HostID, missingMAC.ObservedIP = noMAC, "192.0.2.152"
	sameMAC := f.report("02-00-00-00-00-11")
	for name, report := range map[string]MACConflictReport{
		"IP owned by another host": wrongIP, "host at another IP": otherHost,
		"no incumbent MAC": missingMAC, "identical MAC": sameMAC,
	} {
		_, err := f.repo.RecordMACConflict(f.ctx, report)
		assert.True(t, apierrors.IsConflict(err), "%s: got %v", name, err)
	}
	assertCandidateRows(t, f.database, 0, 0)
	f.assertUntouched(t)
}

func TestRecordMACConflictAcceptedEnrichmentRun(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	_, err := f.database.ExecContext(f.ctx, `INSERT INTO host_observations
		(host_id, observed_ip, device_id_at_observation, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, $3, 'enrichment', $4, 'agent', $5, $6, $7)`,
		f.host, macConflictIP, f.device, report.RunID, report.ObserverID, report.ObserverName, report.ObservedAt)
	require.NoError(t, err)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)

	_, err = f.repo.RecordMACConflict(f.ctx, report)
	assert.True(t, apierrors.IsConflict(err), "got %v", err)
	assertCandidateRows(t, f.database, 0, 0)
	f.assertUntouched(t)
}

func TestRecordMACConflictUnknownHost(t *testing.T) {
	f := newMACConflictFixture(t)

	missing := f.report(macConflictCandidate)
	missing.HostID = uuid.New()
	_, err := f.repo.RecordMACConflict(f.ctx, missing)
	assert.True(t, apierrors.IsNotFound(err), "missing host: got %v", err)

	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at = NOW() WHERE id = $1", f.host)
	require.NoError(t, err)
	_, err = f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	assert.True(t, apierrors.IsNotFound(err), "retired host: got %v", err)
	assertCandidateRows(t, f.database, 0, 0)
}

func TestRecordMACConflictConcurrent(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	other := report
	other.MAC = "02:00:00:00:00:55"
	const copies = 4
	type outcome struct {
		report MACConflictReport
		id     uuid.UUID
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2*copies)
	for range copies {
		for _, r := range []MACConflictReport{report, other} {
			go func() {
				<-start
				id, err := f.repo.RecordMACConflict(f.ctx, r)
				results <- outcome{r, id, err}
			}()
		}
	}
	close(start)
	all := make([]outcome, cap(results))
	for i := range all {
		all[i] = <-results
	}
	rows := f.candidates(t)
	require.Len(t, rows, 1)
	for _, got := range all {
		if got.report.MAC == rows[0].CandidateMAC {
			require.NoError(t, got.err)
			assert.Equal(t, rows[0].ID, got.id)
		} else {
			assert.True(t, apierrors.IsConflict(got.err), "got %v", got.err)
			assert.Equal(t, uuid.Nil, got.id)
		}
	}
	assertCandidateRows(t, f.database, 1, 1)
	f.assertUntouched(t)
}

func TestRecordMACConflictOwnership(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	report.ObserverID = uuid.MustParse(serverObserverID)
	report.ObserverName = "untrusted display name"
	report.ObservedAt = report.ObservedAt.Add(123456789 * time.Nanosecond)
	initial, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	rows := f.observations(t)
	require.Len(t, rows, 1)
	assert.Equal(t, "server", rows[0].ObserverKind)
	assert.Equal(t, "Scanorama server", rows[0].ObserverName)
	assert.True(t, report.ObservedAt.Truncate(time.Microsecond).Equal(rows[0].ObservedAt))

	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	second := f.report(macConflictCandidate)
	unlinked, err := f.repo.RecordMACConflict(f.ctx, second)
	require.NoError(t, err)
	assert.NotEqual(t, initial, unlinked)
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", f.host)
	require.NoError(t, err)
	second.ObserverName = "Renamed"
	for id, retry := range map[uuid.UUID]MACConflictReport{initial: report, unlinked: second} {
		got, err := f.repo.RecordMACConflict(f.ctx, retry)
		require.NoError(t, err)
		assert.Equal(t, id, got)
	}
	rows = f.observations(t)
	require.Len(t, rows, 2)
	assert.Equal(t, "Office agent", rows[0].ObserverName)
	assertCandidateRows(t, f.database, 2, 2)
}

func TestRecordMACConflictRollback(t *testing.T) {
	f := newMACConflictFixture(t)
	_, err := f.database.ExecContext(f.ctx, `ALTER TABLE host_address_candidate_observations
		ADD CONSTRAINT fail_report CHECK (false)`)
	require.NoError(t, err)
	id, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.Error(t, err)
	assert.Equal(t, uuid.Nil, id)
	assertCandidateRows(t, f.database, 0, 0)
	f.assertUntouched(t)
}

func TestRecordMACConflictInconsistentEvidence(t *testing.T) {
	f := newMACConflictFixture(t)
	_, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, `UPDATE host_address_candidates SET candidate_evidence='{"mac":"other"}'`)
	require.NoError(t, err)
	_, err = f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	assert.True(t, apierrors.IsConflict(err), "got %v", err)
	assertCandidateRows(t, f.database, 1, 1)
	f.assertUntouched(t)
}
