//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	reviewEvidenceCandidateMAC = "02:00:00:00:40:09"
	reviewEvidenceDecidedMAC   = "02:00:00:00:40:0a"
	otherMAC                   = "02:00:00:00:40:0d"
)

// discoveryReport records one accepted discovery reply. Only the reported IP
// and MAC matter to shared_discovery_macs; the host just anchors the row.
func (f *mergeTxFixture) discoveryReport(t *testing.T, host uuid.UUID, ip, mac string, run uuid.UUID) {
	t.Helper()
	f.exec(t, `INSERT INTO host_observations
		(host_id, observed_ip, observed_mac, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, $3::macaddr, 'discovery', $4, `+serverObserverSQL+`, now())`, host, ip, mac, run)
}

// shareMAC makes one discovery run report mac at two different IPs, which
// flags it in shared_discovery_macs.
func (f *mergeTxFixture) shareMAC(t *testing.T, mac string) {
	t.Helper()
	run := uuid.New()
	f.discoveryReport(t, f.otherHost, mergeTxIPOther, mac, run)
	f.discoveryReport(t, f.targetHost, mergeTxIPTarget, mac, run)
}

// comparison records an undecided MAC comparison at host with one discovery
// report. The incumbent snapshot names the host's current device and
// revision, and incumbentMAC as the MAC it reported.
func (f *mergeTxFixture) comparison(t *testing.T, host uuid.UUID, key, incumbentMAC, candidateMAC string) uuid.UUID {
	t.Helper()
	candidate := inventoryExec(t, f.database, `INSERT INTO host_address_candidates
		(host_id, evidence_key, incumbent_device_id, incumbent_revision, incumbent_evidence, candidate_evidence)
		SELECT h.id, $2, h.device_id,
			COALESCE((SELECT revision FROM host_address_revisions WHERE host_id = h.id), 0),
			jsonb_build_object('mac', $3::text), jsonb_build_object('mac', $4::text)
		FROM hosts h WHERE h.id = $1
		RETURNING id`, host, key, incumbentMAC, candidateMAC)
	f.exec(t, `INSERT INTO host_address_candidate_observations
		(host_id, candidate_id, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'discovery', $3, `+serverObserverSQL+`, now())`, host, candidate, uuid.New())
	return candidate
}

// decide records a Keep separate for a comparison, as a reviewer would.
func (f *mergeTxFixture) decide(t *testing.T, host, candidate uuid.UUID) {
	t.Helper()
	f.exec(t, `INSERT INTO host_address_decisions
		(host_id, candidate_id, observed_ip, incumbent_device_id, action, evidence_key, basis_version,
		 incumbent_evidence, candidate_evidence, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at, actor_kind)
		SELECT c.host_id, c.id, host(h.ip_address)::inet, c.incumbent_device_id, 'keep_separate',
			c.evidence_key, 'reviewed', c.incumbent_evidence, c.candidate_evidence, 'discovery', $3,
			`+serverObserverSQL+`, now(), 'config_key'
		FROM host_address_candidates c JOIN hosts h ON h.id = c.host_id
		WHERE c.host_id = $1 AND c.id = $2`, host, candidate, uuid.New())
}

func (f *mergeTxFixture) previewState(t *testing.T) *DeviceMergePreview {
	t.Helper()
	p, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, f.target)
	require.NoError(t, err)
	require.NotNil(t, p)
	return p
}

// A device created before names were required can have a blank name. The
// merge audit needs both names, so the preview refuses until one is set.
func TestPreviewDeviceMergeRejectsBlankNames(t *testing.T) {
	cases := []struct {
		name  string
		side  func(f *mergeTxFixture) uuid.UUID
		value string
	}{
		{"empty source name", func(f *mergeTxFixture) uuid.UUID { return f.source }, ""},
		{"whitespace source name", func(f *mergeTxFixture) uuid.UUID { return f.source }, " \t "},
		{"empty target name", func(f *mergeTxFixture) uuid.UUID { return f.target }, ""},
		{"whitespace target name", func(f *mergeTxFixture) uuid.UUID { return f.target }, "  "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeTxFixture(t)
			valid := f.request(t)
			f.exec(t, "UPDATE devices SET name = $2 WHERE id = $1", tc.side(f), tc.value)
			before := f.snapshot(t)

			_, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, f.target)
			requireConflict(t, err)
			requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, valid, configActor()))
			assert.Equal(t, before, f.snapshot(t))

			f.exec(t, "UPDATE devices SET name = 'Named again' WHERE id = $1", tc.side(f))
			f.previewState(t)
		})
	}
}

// SharedMACs lists the source MACs, known or reported by a current address,
// that a discovery run saw at more than one IP. Target MACs and MACs seen at
// a single IP stay out.
func TestPreviewDeviceMergeSharedMACs(t *testing.T) {
	t.Run("none shared", func(t *testing.T) {
		f := newMergeTxFixture(t)
		// One reply per run at one IP is not sharing.
		f.discoveryReport(t, f.wired, mergeTxIPWired, mergeTxMACWired, uuid.New())
		p := f.previewState(t)
		require.NotNil(t, p.SharedMACs, "an empty list encodes as [] not null")
		assert.Empty(t, p.SharedMACs)
	})

	t.Run("source known and current MACs", func(t *testing.T) {
		f := newMergeTxFixture(t)
		// A MAC reported only by a current source address, not yet known.
		f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", mergeTxMACFollowUp, f.wireless)
		f.shareMAC(t, mergeTxMACOld)       // known MAC of the source
		f.shareMAC(t, mergeTxMACFollowUp)  // current address MAC of the source
		f.shareMAC(t, mergeTxMACTarget)    // the target's MAC does not move
		f.shareMAC(t, "02:00:00:00:40:0f") // unrelated to either device
		f.discoveryReport(t, f.wired, mergeTxIPWired, mergeTxMACWired, uuid.New())

		p := f.previewState(t)
		assert.ElementsMatch(t, []string{mergeTxMACOld, mergeTxMACFollowUp}, p.SharedMACs)
	})

	t.Run("retired address MAC", func(t *testing.T) {
		f := newMergeTxFixture(t)
		const retiredMAC = "02:00:00:00:40:0e"
		f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", retiredMAC, f.retired)
		f.shareMAC(t, retiredMAC)
		assert.Empty(t, f.previewState(t).SharedMACs, "a retired address does not move")
	})
}

// PendingMACComparisons counts undecided, current MAC comparisons at the
// addresses that move. Decided or stale comparisons, and those at the
// target, retired or unrelated addresses, are left out.
func TestPreviewDeviceMergePendingMACComparisons(t *testing.T) {
	f := newMergeTxFixture(t)
	assert.Zero(t, f.previewState(t).PendingMACComparisons)

	// Counted: undecided, incumbent unchanged, at a moving address.
	f.comparison(t, f.wired, "wired-pending", mergeTxMACWired, reviewEvidenceCandidateMAC)
	// Decided.
	decided := f.comparison(t, f.wired, "wired-decided", mergeTxMACWired, reviewEvidenceDecidedMAC)
	f.decide(t, f.wired, decided)
	// Stale: the address no longer reports the incumbent MAC that was compared.
	f.comparison(t, f.wired, "wired-stale", mergeTxMACOld, reviewEvidenceCandidateMAC)
	// Not moving: target, retired source and unrelated addresses.
	f.comparison(t, f.targetHost, "target-pending", mergeTxMACTarget, reviewEvidenceCandidateMAC)
	f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", otherMAC, f.otherHost)
	f.comparison(t, f.otherHost, "other-pending", otherMAC, reviewEvidenceCandidateMAC)

	assert.Equal(t, 1, f.previewState(t).PendingMACComparisons)

	t.Run("comparison on a second moving address", func(t *testing.T) {
		f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", mergeTxMACFollowUp, f.wireless)
		f.comparison(t, f.wireless, "wireless-pending", mergeTxMACFollowUp, reviewEvidenceCandidateMAC)
		assert.Equal(t, 2, f.previewState(t).PendingMACComparisons)
	})
}

// A comparison on a retired source address is history, not pending review.
func TestPreviewDeviceMergeIgnoresRetiredComparisons(t *testing.T) {
	f := newMergeTxFixture(t)
	f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", mergeTxMACOld, f.retired)
	f.comparison(t, f.retired, "retired-pending", mergeTxMACOld, reviewEvidenceCandidateMAC)
	assert.Zero(t, f.previewState(t).PendingMACComparisons)
}

// Evidence recorded after the preview changes what the operator would have
// seen, so the reviewed version is stale and the merge writes nothing.
func TestMergeDevicesRejectsNewReviewEvidence(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, f *mergeTxFixture)
		check  func(t *testing.T, p *DeviceMergePreview)
	}{
		{"source MAC becomes shared", func(t *testing.T, f *mergeTxFixture) {
			f.shareMAC(t, mergeTxMACOld)
		}, func(t *testing.T, p *DeviceMergePreview) {
			assert.Equal(t, []string{mergeTxMACOld}, p.SharedMACs)
		}},
		{"comparison held at a moving address", func(t *testing.T, f *mergeTxFixture) {
			f.comparison(t, f.wired, "wired-late", mergeTxMACWired, reviewEvidenceCandidateMAC)
		}, func(t *testing.T, p *DeviceMergePreview) {
			assert.Equal(t, 1, p.PendingMACComparisons)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeTxFixture(t)
			reviewed := f.request(t)
			tc.change(t, f)

			p := f.previewState(t)
			assert.NotEqual(t, reviewed.EvidenceVersion, p.EvidenceVersion)
			tc.check(t, p)

			before := f.snapshot(t)
			requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, reviewed, configActor()))
			assert.Equal(t, before, f.snapshot(t))
			assert.Zero(t, f.count(t, `SELECT count(*) FROM device_merges`))
		})
	}

	t.Run("evidence outside the merge keeps the review current", func(t *testing.T) {
		f := newMergeTxFixture(t)
		reviewed := f.request(t)
		f.shareMAC(t, mergeTxMACTarget)
		f.comparison(t, f.targetHost, "target-late", mergeTxMACTarget, reviewEvidenceCandidateMAC)
		assert.Equal(t, reviewed.EvidenceVersion, f.previewState(t).EvidenceVersion)
	})
}
