package identity

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestConflictCountsIndependentSources(t *testing.T) {
	for _, kind := range []productcatalog.Kind{productcatalog.Hardware, productcatalog.OS} {
		t.Run(string(kind), func(t *testing.T) {
			r, assessed := testResolver(t)
			var first, other Report
			if kind == productcatalog.Hardware {
				first = hardwareReport(testIPhone6, "a", StrengthDevice)
				other = hardwareReport("apple-iphone-15", "c", StrengthDevice)
			} else {
				first = osReport(testUbuntu, "Linux", "a", time.Hour)
				other = osReport("debian", "Linux", "c", 0)
			}
			second := first
			second.Source = "b"
			other.ObservedAt = resolvedAt
			in := testInput(first, other, second)
			got := r.Resolve(in, resolvedAt).Identity
			slices.Reverse(in.Reports)
			assert.Equal(t, got, r.Resolve(in, resolvedAt).Identity)
			a := got.Hardware
			if kind == productcatalog.OS {
				a = got.OS.Answer
				assert.Nil(t, got.OS.Family)
				assert.Equal(t, new("Linux"), got.OS.DisplayFamily())
			}
			assert.Equal(t, AnswerUnidentified, a.State)
			assert.Equal(t, SuggestionsConflicting, a.SuggestionState)
			assert.Equal(t, SupportNotAssessed, a.Support)
			assert.Nil(t, a.ProductID)
			assert.Nil(t, a.Label)
			assert.Nil(t, a.Evidence)
			require.Len(t, a.Suggestions, 2)
			assert.Equal(t, &first.Target.ProductID, a.Suggestions[0].ProductID)
			assert.Equal(t, &other.Target.ProductID, a.Suggestions[1].ProductID)
			assert.Empty(t, r.Findings(in, resolvedAt, "example", nil))
			assert.Empty(t, *assessed)
		})
	}
}

func TestAdapterNameConflictUsesPublicHintStrength(t *testing.T) {
	r, _ := testResolver(t)
	first := hardwareReport(testIPhone6, "dns.reverse", StrengthAdapterName)
	second := hardwareReport("apple-iphone-15", "mdns.name", StrengthAdapterName)
	first.AdapterSeen, second.AdapterSeen = resolvedAt, resolvedAt
	a := r.Resolve(testInput(first, second), resolvedAt).Identity.Hardware
	assert.Equal(t, AnswerUnidentified, a.State)
	assert.Equal(t, SuggestionsConflicting, a.SuggestionState)
	assert.Nil(t, a.ProductID)
	require.NotEmpty(t, a.Suggestions)
	for _, suggestion := range a.Suggestions {
		assert.Equal(t, StrengthHint, suggestion.Source)
	}
}

func TestConflictOrderAndDecisions(t *testing.T) {
	r, _ := testResolver(t)
	first := hardwareReport(testIPhone6, "a", StrengthHint)
	repeat := first
	repeat.Service = "another"
	repeat.Port = 443
	second := hardwareReport("wiim-pro", "b", StrengthHint)
	second.ObservedAt = resolvedAt
	in := testInput(first, repeat, second)
	check := func(want ...string) {
		t.Helper()
		a := r.Resolve(in, resolvedAt).Identity.Hardware
		assert.Equal(t, AnswerUnidentified, a.State)
		assert.Equal(t, SuggestionsConflicting, a.SuggestionState)
		require.Len(t, a.Suggestions, len(want))
		for i := range want {
			assert.Equal(t, &want[i], a.Suggestions[i].ProductID)
		}
		slices.Reverse(in.Reports)
		assert.Equal(t, a, r.Resolve(in, resolvedAt).Identity.Hardware)
	}
	check("wiim-pro", testIPhone6)
	family := hardwareReport("apple-iphone", "family", StrengthHint)
	in.Reports = append(in.Reports, family)
	check(testIPhone6, "wiim-pro")
	sibling := hardwareReport("apple-iphone-15", "c", StrengthHint)
	in.Reports = append(in.Reports, sibling)
	check("apple-iphone", testIPhone6, "apple-iphone-15", "wiim-pro")
	reject := selection("d1", "apple-iphone", time.Hour)
	reject.Action = ActionReject
	in.Decisions = []OperatorDecision{reject}
	check("wiim-pro", testIPhone6, "apple-iphone-15")
	in.Decisions[0].Target = first.Target
	check("apple-iphone-15", "wiim-pro")
	in.Decisions[0] = selection("d1", "wiim-pro", time.Hour)
	chosen := r.Resolve(in, resolvedAt).Identity.Hardware
	assert.Equal(t, AnswerAccepted, chosen.State)
	assert.Equal(t, new("wiim-pro"), chosen.ProductID)
	assert.Equal(t, new(SourceOperator), chosen.Source)
	in.Decisions[0].Action = ActionUnknown
	in.Decisions[0].Target = Target{}
	hidden := r.Resolve(in, resolvedAt).Identity.Hardware
	assert.Equal(t, AnswerUnknown, hidden.State)
	assert.Empty(t, hidden.Suggestions)
}

func TestUnsafeClaimStillBlocksAcceptance(t *testing.T) {
	r, assessed := testResolver(t)
	model := hardwareReport("wiim-pro", "model", StrengthDevice)
	unsafe := hardwareReport("", "service", StrengthReported)
	unsafe.Target.Label = "WiiM Pro <invalid>"
	unsafe.ObservedAt = resolvedAt
	other := unsafe
	other.Source = "another"
	a := r.Resolve(testInput(model, unsafe, other), resolvedAt).Identity.Hardware
	assert.Equal(t, AnswerUnidentified, a.State)
	assert.Equal(t, SuggestionsConflicting, a.SuggestionState)
	require.Len(t, a.Suggestions, 1)
	assert.Equal(t, new("wiim-pro"), a.Suggestions[0].ProductID)
	data, err := json.Marshal(a)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "invalid")
	assert.Empty(t, *assessed)
}

func TestMoreSpecificHardwareIsOnlySuggested(t *testing.T) {
	r, assessed := testResolver(t)
	base := hardwareReport("wiim-pro", "a", StrengthDevice)
	base.ObservedAt = resolvedAt
	plus := hardwareReport("wiim-pro-plus", "b", StrengthDevice)
	reported := hardwareReport("", "c", StrengthReported)
	reported.Target.Label = "WiiM Pro Plus"
	for _, longer := range []Report{plus, reported} {
		in := testInput(base, longer)
		got := r.Resolve(in, resolvedAt).Identity.Hardware
		slices.Reverse(in.Reports)
		assert.Equal(t, got, r.Resolve(in, resolvedAt).Identity.Hardware)
		assert.Equal(t, AnswerUnidentified, got.State)
		assert.Equal(t, SuggestionsConflicting, got.SuggestionState)
		assert.Equal(t, SupportNotAssessed, got.Support)
		require.Len(t, got.Suggestions, 2)
		assert.Equal(t, "WiiM Pro Plus", got.Suggestions[0].Label)
		assert.Equal(t, "WiiM Pro", got.Suggestions[1].Label)
	}
	assert.Empty(t, *assessed)
}

func TestSimilarNameDoesNotRefineAChoice(t *testing.T) {
	r, _ := testResolver(t)
	base := hardwareReport("wiim-pro", "a", StrengthHint)
	plus := hardwareReport("wiim-pro-plus", "b", StrengthHint)
	for _, pair := range [][2]Report{{base, plus}, {plus, base}} {
		in := testInput(pair[1])
		in.Decisions = []OperatorDecision{selection("d1", pair[0].Target.ProductID, time.Hour)}
		got := r.Resolve(in, resolvedAt).Identity.Hardware
		assert.Equal(t, AnswerAccepted, got.State)
		assert.Equal(t, &pair[0].Target.ProductID, got.ProductID)
		require.Len(t, got.Suggestions, 1)
		assert.Equal(t, &pair[1].Target.ProductID, got.Suggestions[0].ProductID)
		assert.False(t, got.Suggestions[0].Refines)
	}
}

func TestMobileFingerprintOnNonMobileClassWithHardwareHint(t *testing.T) {
	r, _ := testResolver(t)
	scan := nmapReport(t, `{"family":"iOS","name":"iOS","accuracy":100,
		"device_class":"printer","open_and_closed_tcp":true}`)
	hint := hardwareReport(testIPhone6, "example", StrengthHint)
	got := r.Resolve(testInput(scan, hint), resolvedAt).Identity
	require.Equal(t, AnswerUnidentified, got.Hardware.State)
	require.Len(t, got.Hardware.Suggestions, 1)
	assert.Equal(t, AnswerUnidentified, got.OS.State)
	assert.Nil(t, got.OS.Family)
	assert.Empty(t, got.OS.Suggestions)
}

func TestMobileFingerprintIgnoresSuggestionOrder(t *testing.T) {
	scan := nmapReport(t, `{"family":"iOS","name":"iOS","accuracy":100,"open_and_closed_tcp":true}`)
	phone := hardwareReport(testIPhone6, "a", StrengthHint)
	desktop := hardwareReport("apple-mac", "b", StrengthHint)
	r, _ := testResolver(t)
	first := r.Resolve(testInput(scan, phone, desktop), resolvedAt).Identity
	phone.Source, desktop.Source = desktop.Source, phone.Source
	second := r.Resolve(testInput(scan, desktop, phone), resolvedAt).Identity
	require.Len(t, first.Hardware.Suggestions, 2)
	require.Len(t, second.Hardware.Suggestions, 2)
	assert.NotEqual(t, first.Hardware.Suggestions[0].ProductID, second.Hardware.Suggestions[0].ProductID)
	assert.Equal(t, AnswerAccepted, first.OS.State)
	assert.Equal(t, first.OS, second.OS)

	extra := phone
	extra.Source = "c"
	assert.Equal(t, AnswerAccepted, r.DetectedOS(testInput(scan, phone, desktop, extra), resolvedAt).State)
	extra.Target = desktop.Target
	assert.Equal(t, AnswerAccepted, r.DetectedOS(testInput(scan, phone, desktop, extra), resolvedAt).State)
}

func TestDifferentProductsOnOneServiceStayAccepted(t *testing.T) {
	r, _ := testResolver(t)
	app := softwareReport(testGitLab, "import", Release{})
	proxy := softwareReport(testNginx, "banner", Release{})
	app.Service, proxy.Service = "https", "https"
	got := r.Resolve(testInput(app, proxy), resolvedAt).Identity.Software
	require.Len(t, got, 2)
	assert.ElementsMatch(t, []*string{new(testGitLab), new(testNginx)}, []*string{got[0].ProductID, got[1].ProductID})
	for i := range got {
		assert.Equal(t, EndpointScope(app.Endpoint), got[i].Scope)
		assert.Equal(t, AnswerAccepted, got[i].State)
		assert.Empty(t, got[i].Suggestions)
	}
}

func TestReceiverRepeatingItsModelCountsOnce(t *testing.T) {
	var v view
	device := hardwareReport("wiim-pro-plus", "airplay.info", StrengthDevice)
	all := []*Report{
		&device,
		new(hardwareReport("wiim-pro-plus", "cast.info", StrengthDevice)),
		new(hardwareReport("wiim-pro-plus", mdnsDeviceSource, StrengthDevice)),
		new(hardwareReport("wiim-pro-plus", mdnsServiceSource, StrengthDevice)),
		new(hardwareReport("wiim-pro-plus", "snmp", StrengthDevice)),
	}
	assert.Equal(t, 1, v.sourceCount(&device, all[:len(all)-1]))
	assert.Equal(t, 2, v.sourceCount(&device, all))
}
