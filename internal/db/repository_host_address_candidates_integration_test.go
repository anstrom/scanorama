//go:build integration

package db

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

func (f *macConflictFixture) pending(t *testing.T, offset, limit int, wantTotal int64) []HostAddressCandidate {
	t.Helper()
	page, total, err := f.repo.GetHostAddressCandidates(f.ctx, f.host, offset, limit)
	require.NoError(t, err)
	require.NotNil(t, page)
	require.Equal(t, wantTotal, total)
	return page
}

func TestHostAddressCandidatesProvenance(t *testing.T) {
	f := newMACConflictFixture(t)
	assert.Empty(t, f.pending(t, 0, 5, 0))
	_, _, err := f.repo.GetHostAddressCandidates(f.ctx, uuid.New(), 0, 5)
	assert.True(t, apierrors.IsNotFound(err))

	latest := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, latest)
	require.NoError(t, err)
	page := f.pending(t, 0, 5, 1)
	require.Len(t, page, 1)
	want := HostAddressReport{
		ObservationKind: "enrichment", RunID: latest.RunID, ObserverID: latest.ObserverID,
		ObserverKind: "agent", ObserverName: latest.ObserverName, ObservedAt: latest.ObservedAt,
	}
	require.Len(t, page[0].EvidenceVersion, 64)
	assert.Equal(t, HostAddressCandidate{
		ReplaceAvailable: true, ReplaceVendor: oui.VendorFor(macConflictCandidate),
		MergeAvailable: true, MergeVendor: oui.VendorFor(macConflictCandidate),
		EvidenceVersion: page[0].EvidenceVersion,
		ID:              id, IPAddress: macConflictIP, IncumbentDeviceID: &f.device,
		IncumbentMAC: macConflictIncumbent, CandidateMAC: macConflictCandidate,
		ReportCount: 1, FirstReport: want, LatestReport: want,
	}, page[0])

	// A delayed report should move only the first observation.
	first := f.report(macConflictCandidate)
	first.ObserverID = uuid.MustParse(serverObserverID)
	first.ObservedAt = latest.ObservedAt.Add(-time.Hour)
	_, err = f.repo.RecordMACConflict(f.ctx, first)
	require.NoError(t, err)
	row := f.pending(t, 0, 5, 1)[0]
	assert.Equal(t, int64(2), row.ReportCount)
	assert.Equal(t, want, row.LatestReport)
	assert.Equal(t, HostAddressReport{
		ObservationKind: "enrichment", RunID: first.RunID, ObserverID: first.ObserverID,
		ObserverKind: "server", ObserverName: serverObserverName, ObservedAt: first.ObservedAt,
	}, row.FirstReport)
	other, total, err := f.repo.GetHostAddressCandidates(f.ctx, f.other, 0, 5)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, other)
	f.assertUntouched(t)
}

func TestHostAddressCandidatesPaging(t *testing.T) {
	f := newMACConflictFixture(t)
	lower := f.report(macConflictCandidate)
	lower.RunID = uuid.MustParse("00000000-0000-0000-0000-000000000010")
	upper := f.report(macConflictCandidate)
	upper.RunID = uuid.MustParse("00000000-0000-0000-0000-000000000020")
	// Different sources with identical timestamps must have a stable order.
	id, err := f.repo.RecordMACConflict(f.ctx, lower)
	require.NoError(t, err)
	_, err = f.repo.RecordMACConflict(f.ctx, upper)
	require.NoError(t, err)
	tied, err := f.repo.RecordMACConflict(f.ctx, f.report("02:00:00:00:00:44"))
	require.NoError(t, err)
	newest := f.report("02:00:00:00:00:55")
	newest.ObservedAt = newest.ObservedAt.Add(time.Hour)
	recent, err := f.repo.RecordMACConflict(f.ctx, newest)
	require.NoError(t, err)
	order := []string{id.String(), tied.String()}
	slices.Sort(order)
	for offset, want := range append([]string{recent.String()}, order...) {
		page := f.pending(t, offset, 1, 3)
		require.Len(t, page, 1)
		assert.Equal(t, want, page[0].ID.String())
		if page[0].ID == id {
			assert.Equal(t, upper.RunID, page[0].FirstReport.RunID)
			assert.Equal(t, lower.RunID, page[0].LatestReport.RunID)
		}
	}
	assert.Empty(t, f.pending(t, 3, 1, 3))
}

func TestHostAddressCandidatesOwnership(t *testing.T) {
	f := newMACConflictFixture(t)
	_, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)
	original := f.pending(t, 0, 1, 1)[0]
	assert.False(t, original.IncumbentChanged)
	original.IncumbentChanged = true
	original.ReplaceAvailable = false
	original.ReplaceVendor = ""
	original.MergeAvailable = false
	original.MergeVendor = ""
	original.EvidenceVersion = ""
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id = NULL WHERE id = $1", f.host)
	require.NoError(t, err)
	assert.Equal(t, original, f.pending(t, 0, 1, 1)[0])
	_, err = f.database.ExecContext(f.ctx,
		"UPDATE hosts SET device_id = $2, mac_address = $3 WHERE id = $1", f.host, f.device, macConflictCandidate)
	require.NoError(t, err)
	assert.Equal(t, original, f.pending(t, 0, 1, 1)[0])
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at = NOW() WHERE id = $1", f.host)
	require.NoError(t, err)
	assert.Empty(t, f.pending(t, 0, 1, 0))
	assertCandidateRows(t, f.database, 1, 1)
}

func TestHostAddressCandidatesResolved(t *testing.T) {
	f := newMACConflictFixture(t)
	for _, mac := range []string{macConflictCandidate, "02:00:00:00:00:44", "02:00:00:00:00:55"} {
		_, err := f.repo.RecordMACConflict(f.ctx, f.report(mac))
		require.NoError(t, err)
	}
	rows := f.candidates(t)
	require.Len(t, rows, 3)
	// Decisions may outlive their candidate. Both its ID and its evidence
	// key can identify a resolved comparison for this particular host.
	for i := range 2 {
		fields := newAddressDecision()
		fields["host_id"], fields["observed_ip"] = f.host, macConflictIP
		if i == 0 {
			fields["candidate_id"] = rows[i].ID
		} else {
			fields["evidence_key"] = rows[i].Key
		}
		_, err := f.database.NamedExecContext(f.ctx, insertAddressDecision, fields)
		require.NoError(t, err)
	}
	// No reports means there is no source to review.
	orphan := newAddressCandidate(f.host, "orphan")
	_, err := orphan.insert(f.ctx, f.database)
	require.NoError(t, err)
	page := f.pending(t, 0, 1, 1)
	require.Len(t, page, 1)
	assert.Equal(t, rows[2].ID, page[0].ID)
	f.assertUntouched(t)
}

func TestHostAddressCandidatesExcludeUnsupportedEvidence(t *testing.T) {
	f := newMACConflictFixture(t)
	for _, evidence := range []string{
		`{"name":"other.local"}`, `{"mac":{"secret":"do not expose"}}`, `{"mac":"02:00:00:00:00:01","name":"new"}`,
	} {
		c := newAddressCandidate(f.host, uuid.NewString())
		c.candidate = evidence
		id, err := c.insert(f.ctx, f.database)
		require.NoError(t, err)
		o := newCandidateObservation(f.host, id, uuid.New(), "enrichment")
		require.NoError(t, o.insert(f.ctx, f.database))
	}
	assert.Empty(t, f.pending(t, 0, 1, 0))
}

// A UTC instant valid on the wire can fall in year 10000 in the database
// session timezone. It must not prevent decoding the entire page.
func TestHostAddressCandidatesUTC(t *testing.T) {
	f := newMACConflictFixture(t)
	f.database.SetMaxOpenConns(1)
	_, err := f.database.ExecContext(f.ctx, "SET TIME ZONE 'Pacific/Auckland'")
	require.NoError(t, err)
	report := f.report(macConflictCandidate)
	report.ObservedAt = time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	_, err = f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	page := f.pending(t, 0, 5, 1)
	require.Len(t, page, 1)
	assert.Equal(t, report.ObservedAt, page[0].FirstReport.ObservedAt)
	assert.Equal(t, report.ObservedAt, page[0].LatestReport.ObservedAt)
}
