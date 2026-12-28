package db

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// Each rule is applied to the records a and b in both directions, as in the
// integration tests that merge the same pairs.
func TestPlanMergeAddress(t *testing.T) {
	seen := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := func(status string, seen time.Time) mergeRecord {
		return mergeRecord{Status: status, LastSeen: sql.NullTime{Time: seen, Valid: true},
			MAC: sql.NullString{String: "02:00:00:00:00:a1", Valid: true}, HasVendor: true}
	}
	with := func(r mergeRecord, changes ...func(*mergeRecord)) mergeRecord {
		for _, change := range changes {
			change(&r)
		}
		return r
	}
	vacated := func(r *mergeRecord) { r.IPVacated = true }
	floating := func(r *mergeRecord) { r.IsVIP = true }
	noMAC := func(r *mergeRecord) { r.MAC, r.HasVendor = sql.NullString{}, false }
	undated := func(r *mergeRecord) { r.LastSeen = sql.NullTime{} }

	up, gone := at(HostStatusUp, seen), at(HostStatusGone, seen.Add(-time.Hour))
	kept := mergeAddressPlan{from: mergeTarget, mac: mergeTarget, vendor: mergeTarget, retireSource: true}
	keptAlone := mergeAddressPlan{from: mergeTarget, mac: mergeTarget, vendor: mergeTarget}
	adopted := mergeAddressPlan{from: mergeSource, mac: mergeTarget, vendor: mergeTarget}
	adoptedFloating := mergeAddressPlan{from: mergeSource, mac: mergeSource, vendor: mergeSource}
	stopsFloating := mergeAddressPlan{from: mergeSource, mac: mergeSource, vendor: mergeSource, forgetTargetMACs: true}
	for _, tc := range []struct {
		name         string
		a, b         mergeRecord
		intoA, intoB mergeAddressPlan
	}{
		{"both up", up, at(HostStatusUp, seen.Add(time.Hour)), kept, kept},
		{"one gone and older", gone, up, adopted, kept},
		{"one down and older", at(HostStatusDown, seen.Add(-time.Hour)), up, adopted, kept},
		{"one of unknown status and older", at(HostStatusUnknown, seen.Add(-time.Hour)), up, adopted, kept},
		{"one gone, seen at the same time", at(HostStatusGone, seen), up, kept, kept},
		{"one gone but newer", at(HostStatusGone, seen.Add(time.Hour)), up, kept, kept},
		{"one gone, never seen", with(gone, undated), up, kept, kept},
		{"one gone, the live one never seen", gone, with(up, undated), kept, kept},
		{"both gone", gone, at(HostStatusGone, seen), kept, kept},
		{"one vacated", with(gone, vacated), up, adopted, keptAlone},
		{"one vacated, the other gone and older", with(gone, vacated), at(HostStatusGone, seen.Add(-48*time.Hour)),
			adopted, keptAlone},
		{"both vacated", with(gone, vacated), with(gone, vacated), keptAlone, keptAlone},
		{"floating and vacated", with(gone, vacated, floating), up, stopsFloating, keptAlone},
		{"floating, the other gone and older", gone, with(up, floating), adoptedFloating, kept},
		{"both floating", with(gone, floating), with(up, floating), adoptedFloating, kept},
		{"one without a MAC", with(up, noMAC), up,
			mergeAddressPlan{from: mergeTarget, mac: mergeSource, vendor: mergeSource, retireSource: true}, kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.intoA, planMergeAddress(&tc.a, &tc.b), "b into a")
			assert.Equal(t, tc.intoB, planMergeAddress(&tc.b, &tc.a), "a into b")
		})
	}
}

func TestPlanMergeFields(t *testing.T) {
	os := func(p mergeFieldPlan) mergeSide { return p.os }
	deviceType := func(p mergeFieldPlan) mergeSide { return p.deviceType }
	hostname := func(p mergeFieldPlan) mergeSide { return p.hostname }
	customName := func(p mergeFieldPlan) mergeSide { return p.customName }
	product := func(p mergeFieldPlan) mergeSide { return p.product }
	const (
		target, source, neither = mergeTarget, mergeSource, mergeNeither
		inferred                = DeviceTypeSourceInferred
	)
	named := func(source string) mergeRecord { return mergeRecord{HasHostname: true, HostnameSource: source} }
	for _, tc := range []struct {
		name         string
		field        func(mergeFieldPlan) mergeSide
		a, b         mergeRecord
		intoA, intoB mergeSide
	}{
		{"both typed", hostname, named("manual"), named("manual"), target, target},
		{"one typed", hostname, named("manual"), named("ptr"), target, source},
		{"neither typed", hostname, named("ptr"), named(""), target, target},
		{"one unnamed", hostname, named("ptr"), mergeRecord{HostnameSource: "manual"}, target, source},
		{"both unnamed", hostname, mergeRecord{HostnameSource: "manual"}, mergeRecord{}, neither, neither},
		{"both", customName, mergeRecord{HasCustomName: true}, mergeRecord{HasCustomName: true}, target, target},
		{"one", customName, mergeRecord{HasCustomName: true}, mergeRecord{}, target, source},
		{"none", customName, mergeRecord{}, mergeRecord{}, neither, neither},

		{"manual, confirmed", os, mergeRecord{OSSource: "manual"}, mergeRecord{OSSource: "confirmed"}, target, target},
		{"manual, detected", os, mergeRecord{OSSource: "manual"}, mergeRecord{HasOSFamily: true}, target, source},
		{"family, name", os, mergeRecord{HasOSFamily: true}, mergeRecord{HasOSName: true, HasOSVersion: true},
			target, source},
		{"name, version", os, mergeRecord{HasOSName: true}, mergeRecord{HasOSVersion: true, HasOSDetails: true},
			target, source},
		{"version, details", os, mergeRecord{HasOSVersion: true}, mergeRecord{HasOSDetails: true}, target, source},
		{"details, nothing", os, mergeRecord{HasOSDetails: true}, mergeRecord{}, target, source},
		{"nothing", os, mergeRecord{}, mergeRecord{}, target, target},

		{"confirmed, manual", deviceType, mergeRecord{DeviceType: "nas", DeviceTypeSource: "confirmed"},
			mergeRecord{DeviceType: "unknown", DeviceTypeSource: "manual"}, target, target},
		{"manual unknown, inferred", deviceType, mergeRecord{DeviceType: "unknown", DeviceTypeSource: "manual"},
			mergeRecord{DeviceType: "nas", DeviceTypeSource: inferred}, target, source},
		{"known, unknown", deviceType, mergeRecord{DeviceType: "nas"},
			mergeRecord{DeviceType: "unknown", HasDeviceTypeEvidence: true}, target, source},
		{"unknown with evidence, without", deviceType, mergeRecord{DeviceType: "unknown", HasDeviceTypeEvidence: true},
			mergeRecord{DeviceType: "unknown"}, target, source},
		{"unknown, unclassified", deviceType, mergeRecord{DeviceType: "unknown"},
			mergeRecord{HasDeviceTypeEvidence: true}, target, source},

		{"both answered", product, mergeRecord{HasProductAnswer: true}, mergeRecord{HasProductAnswer: true},
			target, target},
		{"one answered", product, mergeRecord{HasProductAnswer: true}, mergeRecord{}, target, source},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.intoA, tc.field(planMergeFields(&tc.a, &tc.b)), "b into a")
			assert.Equal(t, tc.intoB, tc.field(planMergeFields(&tc.b, &tc.a)), "a into b")
		})
	}
}

func TestPlanMerge_Tags(t *testing.T) {
	plan, err := planMerge(&mergeRecord{Tags: []string{"b", " A "}}, &mergeRecord{Tags: []string{"a", "", "0"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"0", "a", "b"}, plan.tags)

	plan, err = planMerge(&mergeRecord{}, &mergeRecord{})
	require.NoError(t, err)
	assert.NotNil(t, plan.tags, "the column refuses NULL")

	var many mergeRecord
	for i := range MaxHostTagCount {
		many.Tags = append(many.Tags, fmt.Sprintf("tag%d", i))
	}
	_, err = planMerge(&many, &mergeRecord{Tags: []string{"one-more"}})
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
}

// An entry whose plan field is never set would store NULL without an error. Only
// names have a rule that gives neither record's value, and these records have
// names.
func TestMergeColumns_HaveADecision(t *testing.T) {
	named := mergeRecord{HasHostname: true, HasCustomName: true}
	adopting := mergeRecord{HasHostname: true, HasCustomName: true, IPVacated: true}
	for name, target := range map[string]*mergeRecord{"address kept": &named, "address adopted": &adopting} {
		plan, err := planMerge(target, &named)
		require.NoError(t, err)
		for _, group := range mergeColumns {
			assert.Contains(t, []mergeSide{mergeTarget, mergeSource}, group.from(&plan), "%s: %v", name, group.columns)
		}
	}
}

// A column in two entries would have two rules, and make the statement invalid.
func TestMergeColumns_AreSetOnce(t *testing.T) {
	seen := make(map[string]bool)
	for _, group := range mergeColumns {
		for _, column := range group.columns {
			assert.False(t, seen[column], column)
			seen[column] = true
		}
	}
}
