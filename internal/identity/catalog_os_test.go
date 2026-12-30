package identity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestCatalogOS(t *testing.T) {
	r, assessed := testResolver(t)
	tv := hardwareReport("apple-tv-4k-1", "mdns.service", StrengthDevice)
	got := r.Resolve(testInput(tv), resolvedAt)
	os := got.Identity.OS
	require.NotNil(t, os.Shown)
	assert.Equal(t, "tvOS", os.Shown.Label)
	assert.Equal(t, "catalog", os.Shown.Source)
	assert.Equal(t, &tv.ObservedAt, os.Shown.ObservedAt)
	assert.Nil(t, os.Version)
	assert.Nil(t, os.Family)
	assert.False(t, got.Established.OS.Settled())
	assert.Equal(t, SupportNotAssessed, os.Support)
	assert.Len(t, *assessed, 1)
	assert.Contains(t, got.Products, "apple-tvos")

	for id, want := range map[string]string{
		"synology-ds923-plus": "DSM", "apple-iphone-15": "iOS", "lg-webos-tv": "webOS",
		"ubiquiti-udr7": "UniFi OS", "ubiquiti-udm-pro": "UniFi OS", "devialet-dione": "Devialet OS",
	} {
		answer := r.Resolve(testInput(hardwareReport(id, "device", StrengthDevice)), resolvedAt).Identity.OS
		require.NotNil(t, answer.Shown, id)
		assert.Equal(t, want, answer.Shown.Label)
	}
}

func TestCatalogOSRequiresCurrentHardware(t *testing.T) {
	r, _ := testResolver(t)
	tv := hardwareReport("apple-tv-hd", "mdns.service", StrengthDevice)
	for _, id := range []string{"", "apple-tv", "apple-tv-3", "apple-mac", "ubiquiti", "ubiquiti-u6-lr",
		"google-nest-audio", "denon-avc-x4800h", "signify-hue-bridge-v2"} {
		assert.Nil(t, r.Resolve(testInput(hardwareReport(id, "device", StrengthDevice)), resolvedAt).Identity.OS.Shown)
	}
	for _, change := range []func(*ResolverInput){
		func(in *ResolverInput) { in.Host.Period++ },
		func(in *ResolverInput) { in.Host.Virtual = true },
		func(in *ResolverInput) { in.Reports[0].ObservedAt = resolvedAt.Add(-defaultMaxAge) },
		func(in *ResolverInput) { in.Reports[0].Strength = StrengthHint },
		func(in *ResolverInput) {
			d := selection("unknown", "", 0)
			d.Action = ActionUnknown
			in.Decisions = []OperatorDecision{d}
		},
		func(in *ResolverInput) {
			d := selection("reject", "apple-tvos", 0)
			d.Action, d.Kind = ActionReject, productcatalog.OS
			in.Decisions = []OperatorDecision{d}
		},
	} {
		in := testInput(tv)
		change(in)
		assert.Nil(t, r.Resolve(in, resolvedAt).Identity.OS.Shown)
	}
}

func TestCatalogOSPrecedence(t *testing.T) {
	r, _ := testResolver(t)
	tv := hardwareReport("apple-tv-hd", "mdns.service", StrengthDevice)
	choice := selection("manual", "debian", time.Hour)
	choice.Kind = productcatalog.OS
	manual := testInput(tv)
	manual.Decisions = []OperatorDecision{choice}
	chosen := r.Resolve(manual, resolvedAt).Identity.OS
	require.NotNil(t, chosen.Shown)
	assert.Equal(t, "Debian", chosen.Shown.Label)
	assert.Equal(t, "operator", chosen.Shown.Source)

	report := osReport("debian", "Linux", "snmp", 2*time.Hour)
	report.Release.Version = "12"
	in := testInput(tv, report)
	os := r.Resolve(in, resolvedAt).Identity.OS
	require.NotNil(t, os.Shown)
	assert.Equal(t, "Debian 12", os.Shown.Label)
	assert.Empty(t, os.Suggestions)
	assert.Equal(t, SuggestionsEmpty, os.SuggestionState)
	pin := selection("pin", "apple-tvos", time.Hour)
	pin.Kind = productcatalog.OS
	in.Decisions = []OperatorDecision{pin}
	os = r.Resolve(in, resolvedAt).Identity.OS
	require.NotNil(t, os.Shown)
	assert.Equal(t, "operator", os.Shown.Source)
	assert.Equal(t, "tvOS", os.Shown.Label)
	assert.Nil(t, os.Version)

	a, b := r.Resolve(testInput(tv), resolvedAt), r.Resolve(testInput(report), resolvedAt)
	members := []DeviceMember{{ID: "a", Result: &a}, {ID: "b", Result: &b}}
	assert.Equal(t, 1, r.Device(members).OS)
	b = r.Resolve(&ResolverInput{Decisions: []OperatorDecision{selection("replace", "apple-mac", 0)}}, resolvedAt)
	assert.Nil(t, r.Device(members).DisplayOS(members).Shown)
}
