package identity

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	testAddress = "192.0.2.10"
	testPeriod  = 3
	testNginx   = "nginx"
	testGitLab  = "gitlab"
	testIPhone6 = "apple-iphone-6"
	testUbuntu  = "ubuntu"
)

var resolvedAt = time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)

// testResolver uses the bundled catalog and records what it assesses.
func testResolver(t *testing.T) (r *Resolver, assessed *[]lifecycle.Input) {
	t.Helper()
	catalog, err := DefaultCatalog()
	require.NoError(t, err)
	assessed = new([]lifecycle.Input)
	return &Resolver{Products: catalog.ProductInfo, Assess: func(in lifecycle.Input) lifecycle.Result {
		*assessed = append(*assessed, in)
		schedule := lifecycle.Bundled()
		return lifecycle.Evaluate(schedule, in, schedule.FetchedAt, 0)
	}}, assessed
}

func testInput(reports ...Report) *ResolverInput {
	return &ResolverInput{Host: HostFacts{Address: testAddress, Period: testPeriod}, Reports: reports}
}

func hardwareReport(product, source string, strength Strength) Report {
	return Report{
		ID: product, Kind: productcatalog.Hardware, Endpoint: Endpoint{Address: testAddress}, Period: testPeriod,
		Target: Target{ProductID: product}, Source: source, Strength: strength, ObservedAt: resolvedAt.Add(-time.Hour),
	}
}

func softwareReport(product, source string, release Release) Report {
	return Report{
		ID: product, Kind: productcatalog.Software, Period: testPeriod, Target: Target{ProductID: product},
		Endpoint: Endpoint{Address: testAddress, Transport: "tcp", Port: 443}, Release: release,
		Source: source, Strength: StrengthObserved, ObservedAt: resolvedAt.Add(-time.Hour),
	}
}

func selection(id, product string, age time.Duration) OperatorDecision {
	return OperatorDecision{
		ID: id, Action: ActionSelect, Kind: productcatalog.Hardware, Scope: HostScope(),
		Target: Target{ProductID: product}, DecidedAt: resolvedAt.Add(-age),
	}
}

// Only an accepted product of the catalog reaches lifecycle.
func TestOnlyAcceptedCatalogProductsAreAssessed(t *testing.T) {
	private := func(id string) (ProductInfo, bool) {
		return ProductInfo{Kind: productcatalog.Hardware, Name: id, Private: true}, true
	}
	label := selection("d1", "", time.Hour)
	label.Target = Target{Label: "iPhone 6"}
	rejection := selection("d2", testIPhone6, time.Hour)
	rejection.Action = ActionReject
	tests := []struct {
		name      string
		decisions []OperatorDecision
		strength  Strength // of a report about the iPhone 6
		products  ProductLookup
		want      SupportState
		assessed  int
	}{
		{"accepted choice", []OperatorDecision{selection("d1", testIPhone6, time.Hour)}, "", nil, SupportEnded, 1},
		{"accepted observation", nil, StrengthObserved, nil, SupportEnded, 1},
		{"hint", nil, StrengthHint, nil, SupportNotAssessed, 0},
		{"private match", nil, StrengthPrivate, nil, SupportNotAssessed, 0},
		{"label with the name of a product", []OperatorDecision{label}, "", nil, SupportNotAssessed, 0},
		{"rejected observation", []OperatorDecision{rejection}, StrengthObserved, nil, SupportNotAssessed, 0},
		{"disputed choice", []OperatorDecision{selection("d1", testIPhone6, time.Hour), rejection}, "", nil,
			SupportNotAssessed, 0},
		{"stale choice", []OperatorDecision{selection("d1", testIPhone6, defaultMaxAge)}, "", nil,
			SupportNeedsReview, 0},
		{"private product", []OperatorDecision{selection("d1", testIPhone6, time.Hour)}, "", private,
			SupportNotAssessed, 0},
		{"product that left the catalog", []OperatorDecision{selection("d1", "retired-phone", time.Hour)}, "", nil,
			SupportNotAssessed, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r, assessed := testResolver(t)
			if test.products != nil {
				r.Products = test.products
			}
			in := testInput()
			if test.strength != "" {
				in.Reports = []Report{hardwareReport(testIPhone6, "source", test.strength)}
			}
			in.Decisions = test.decisions
			got := r.Resolve(in, resolvedAt).Identity.Hardware
			assert.Equal(t, test.want, got.Support)
			assert.Len(t, *assessed, test.assessed)
			if got.State == AnswerAccepted {
				require.NotNil(t, got.Label)
				assert.NotEmpty(t, *got.Label)
			}
		})
	}
}

// A distribution maintains its own GitLab package, so the schedule of the vendor
// says nothing about it.
func TestPackagerIsPartOfTheAssessment(t *testing.T) {
	release := Release{Version: "17.8.2"}
	vendor := softwareReport(testGitLab, "import-a", release)
	other := softwareReport(testGitLab, "import-b", release) // sorts before the distribution
	packaged := softwareReport(testGitLab, "import-c", release)
	packaged.PackageSource = "distribution"
	other.PackageSource = testGitLab
	for _, test := range []struct {
		name    string
		reports []Report
		want    SupportState
	}{
		{"vendor", []Report{vendor}, SupportEnded},
		{"distribution", []Report{packaged}, SupportUnknown},
		{"sources disagree", []Report{other, packaged}, SupportUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, _ := testResolver(t)
			got := r.Resolve(testInput(test.reports...), resolvedAt).Identity.Software
			require.Len(t, got, 1)
			assert.Equal(t, test.want, got[0].Support)
		})
	}
}

// Sources that differ about a release leave the detail empty. That is not the same
// as a release without it, which support can have ended for.
func TestAmbiguousReleaseIsNotAssessed(t *testing.T) {
	const ended = "17.8.2"
	choice := selection("d1", testGitLab, 2*time.Hour)
	choice.Kind = productcatalog.Software
	choice.Scope = EndpointScope(softwareReport("", "", Release{}).Endpoint)
	versionChoice := choice
	versionChoice.Release.Version = ended
	custom := func(build string) Release { return Release{Version: ended, Build: build} }
	edition := func(name string) Release { return Release{Version: ended, Edition: name} }
	stated, open := []OperatorDecision{versionChoice}, []OperatorDecision{choice}
	for name, test := range map[string]struct {
		a, b      Release
		decisions []OperatorDecision
		want      SupportState
	}{
		"equal reports":        {custom(""), custom(""), nil, SupportEnded},
		"builds":               {custom("a"), custom("b"), nil, SupportUnknown},
		"one build":            {custom(""), custom("b"), nil, SupportUnknown},
		"editions":             {edition("ce"), edition("extended"), nil, SupportUnknown},
		"versions":             {custom(""), Release{Version: "17.8.1"}, nil, SupportUnknown},
		"equal for a choice":   {custom(""), custom(""), open, SupportEnded},
		"builds of a choice":   {custom("a"), custom("b"), open, SupportUnknown},
		"builds of a version":  {custom("a"), custom("b"), stated, SupportUnknown},
		"editions of a choice": {edition("ce"), edition("ee"), stated, SupportUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := testResolver(t)
			in := testInput(softwareReport(testGitLab, "a", test.a), softwareReport(testGitLab, "b", test.b))
			in.Decisions = test.decisions
			got := r.Resolve(in, resolvedAt).Identity.Software
			require.Len(t, got, 1)
			assert.Equal(t, test.want, got[0].Support)
			assert.Equal(t, AnswerAccepted, got[0].State)
			if test.a.Build != test.b.Build && test.a.Build != "" {
				assert.Nil(t, got[0].Build)
			}
			if test.a.Edition != test.b.Edition {
				assert.Nil(t, got[0].Edition)
			}
		})
	}
}

// A local product takes the place of the hints for a bundled one. What the device
// reports about itself is no hint.
func TestOverriddenProductHasNoHints(t *testing.T) {
	r, _ := testResolver(t)
	bundled := r.Products
	r.Products = func(id string) (ProductInfo, bool) {
		p, ok := bundled(id)
		p.Overridden = id == testIPhone6
		return p, ok
	}
	for strength, want := range map[Strength]AnswerState{
		StrengthHint:    AnswerUnidentified,
		StrengthPrivate: AnswerUnidentified, StrengthObserved: AnswerAccepted,
	} {
		in := testInput(hardwareReport(testIPhone6, "source", strength))
		answer := r.Resolve(in, resolvedAt).Identity.Hardware
		assert.Equal(t, want, answer.State, strength)
		assert.Equal(t, strength != StrengthHint, answer.Shown != nil)
	}
}

// What a source said before does not come back when its newest report says nothing.
func TestOnlyTheNewestReportOfASourceCounts(t *testing.T) {
	r, _ := testResolver(t)
	bundled := r.Products
	r.Products = func(id string) (ProductInfo, bool) {
		p, ok := bundled(id)
		p.Overridden = id == testIPhone6
		return p, ok
	}
	for name, newest := range map[string]Report{
		"overridden hint": hardwareReport(testIPhone6, "source", StrengthHint),
		"unmapped vendor": hardwareReport("", AdapterSource, StrengthHint),
	} {
		earlier := hardwareReport("apple-iphone-13", newest.Source, newest.Strength)
		earlier.ObservedAt = resolvedAt.Add(-2 * time.Hour)
		got := r.Resolve(testInput(earlier, newest), resolvedAt).Identity.Hardware
		assert.Equal(t, AnswerUnidentified, got.State, name)
		assert.Nil(t, got.Shown, name)
		got = r.Resolve(testInput(earlier), resolvedAt).Identity.Hardware
		assert.NotNil(t, got.Shown, name)
		assert.Equal(t, AnswerUnidentified, got.State, name)
	}
}

func osReport(product, family, source string, age time.Duration) Report {
	r := hardwareReport(product, source, StrengthObserved)
	r.Kind, r.Release.Family, r.ObservedAt = productcatalog.OS, family, resolvedAt.Add(-age)
	return r
}

func TestClusterAddressHasNoDevice(t *testing.T) {
	r, _ := testResolver(t)
	in := testInput(hardwareReport(testIPhone6, "model", StrengthObserved),
		osReport(testUbuntu, "Linux", "scan", time.Hour))
	in.Host.ClusterAddress = true
	in.HardwareDescription = "Server"
	got := r.Resolve(in, resolvedAt).Identity
	assert.Equal(t, AnswerUnidentified, got.Hardware.State)
	assert.Nil(t, got.Hardware.Description)
	assert.Equal(t, AnswerUnidentified, got.OS.State)
	assert.Nil(t, got.OS.Family)
}

// A report can name just the family of an OS. That agrees with an OS of the family
// and is nothing to suggest.
func TestOSReportWithoutAName(t *testing.T) {
	pin := selection("d1", testUbuntu, time.Hour)
	pin.Kind, pin.Release.Family = productcatalog.OS, "Linux"
	ubuntu := osReport(testUbuntu, "Linux", "a", 2*time.Hour)
	linux, windows := osReport("", "Linux", "b", time.Hour), osReport("", "Windows", "c", time.Hour)
	hint := linux
	hint.Strength = StrengthHint
	for name, test := range map[string]struct {
		decisions   []OperatorDecision
		reports     []Report
		state       AnswerState
		product     string
		family      string
		suggestions SuggestionState
	}{
		"alone":            {nil, []Report{linux}, AnswerAccepted, "", "Linux", SuggestionsEmpty},
		"with a name":      {nil, []Report{linux, ubuntu}, AnswerAccepted, testUbuntu, "Linux", SuggestionsEmpty},
		"against a name":   {nil, []Report{windows, ubuntu}, AnswerUnidentified, "", "", SuggestionsConflicting},
		"against a family": {nil, []Report{windows, linux}, AnswerUnidentified, "", "", SuggestionsConflicting},
		"beside a pin": {[]OperatorDecision{pin}, []Report{linux}, AnswerAccepted, testUbuntu, "Linux",
			SuggestionsEmpty},
		"against a pin": {[]OperatorDecision{pin}, []Report{windows}, AnswerAccepted, testUbuntu, "Linux",
			SuggestionsEmpty},
		"hint": {nil, []Report{hint}, AnswerUnidentified, "", "", SuggestionsEmpty},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := testResolver(t)
			in := testInput(test.reports...)
			in.Decisions = test.decisions
			got := r.Resolve(in, resolvedAt).Identity.OS
			assert.Equal(t, test.state, got.State)
			assert.Equal(t, nullable(test.product), got.ProductID)
			assert.Equal(t, nullable(test.family), got.Family)
			assert.Equal(t, test.suggestions, got.SuggestionState)
			if test.suggestions == SuggestionsConflicting {
				require.Len(t, got.Suggestions, 2)
				assert.Equal(t, got.DisplayFamily(), &got.Suggestions[0].Label)
				assert.Nil(t, got.Suggestions[0].ProductID)
			} else {
				assert.Empty(t, got.Suggestions)
			}
		})
	}
}

// A pin of just a family has no product that a report could name.
func TestFamilyPinIsRenewedByItsFamily(t *testing.T) {
	pin := selection("d1", "", 40*24*time.Hour)
	pin.Kind, pin.Release.Family = productcatalog.OS, "Linux"
	for family, want := range map[string]AnswerEvidence{
		"Linux":   {State: EvidenceFresh, ObservedAt: resolvedAt.Add(-time.Hour), Source: "scan"},
		"Windows": {State: EvidenceStale, ObservedAt: pin.DecidedAt, Source: string(SourceOperator)},
	} {
		r, _ := testResolver(t)
		in := testInput(osReport("", family, "scan", time.Hour))
		in.Decisions = []OperatorDecision{pin}
		got := r.Resolve(in, resolvedAt).Identity.OS
		assert.Equal(t, "Linux", *got.Family)
		assert.Equal(t, want, *got.Evidence, family)
	}
}

// Decisions of the store have one form already. The resolver doesn't rely on it.
func TestDecisionScopesHaveOneForm(t *testing.T) {
	report := softwareReport(testNginx, "source", Release{})
	report.VirtualHost = "app.test"
	rejection := selection("d1", testNginx, time.Hour)
	rejection.Action, rejection.Kind = ActionReject, productcatalog.Software
	rejection.Scope = Scope{ScopeEndpoint, Endpoint{"::ffff:" + testAddress, "TCP", 443, "App.Test."}}
	r, _ := testResolver(t)
	in := testInput(report)
	in.Decisions = []OperatorDecision{rejection}
	got := r.Resolve(in, resolvedAt)
	assert.Equal(t, DecisionLive, got.States["d1"])
	require.Len(t, got.Identity.Software, 1)
	assert.Equal(t, AnswerUnidentified, got.Identity.Software[0].State)
	assert.Len(t, got.Identity.Software[0].Rejected, 1)
	assert.Equal(t, "TCP", in.Decisions[0].Scope.Transport, "the input is left alone")
}

// A report of no known strength is a mistake of the caller and proves nothing.
func TestUnknownStrengthIsIgnored(t *testing.T) {
	for _, strength := range []Strength{"", "Observed"} {
		r, assessed := testResolver(t)
		in := testInput(hardwareReport(testIPhone6, "source", strength))
		assert.Equal(t, AnswerUnidentified, r.Resolve(in, resolvedAt).Identity.Hardware.State)
		in.Decisions = []OperatorDecision{selection("d1", testIPhone6, 40*24*time.Hour)}
		assert.Equal(t, SupportNeedsReview, r.Resolve(in, resolvedAt).Identity.Hardware.Support)
		assert.Empty(t, *assessed)
		// Nor does it replace what the source reported before or open a port.
		earlier := softwareReport(testNginx, "source", Release{})
		earlier.ObservedAt = earlier.ObservedAt.Add(-time.Hour)
		later := softwareReport(testNginx, "source", Release{})
		later.Strength = strength
		assert.Len(t, r.Resolve(testInput(earlier, later), resolvedAt).Identity.Software, 1)
	}
}

func TestObservationAtTheTimeOfTheDecision(t *testing.T) {
	choice := selection("d1", testNginx, time.Hour)
	choice.Kind, choice.Release.Version = productcatalog.Software, "1.40"
	report := softwareReport(testNginx, "source", Release{Version: "1.41"})
	choice.Scope = EndpointScope(report.Endpoint)
	for after, want := range map[time.Duration]SupportState{
		-time.Microsecond: SupportUnknown, 0: SupportUnknown, time.Microsecond: SupportNeedsReview,
	} {
		report.ObservedAt = choice.DecidedAt.Add(after)
		r, _ := testResolver(t)
		in := testInput(report)
		in.Decisions = []OperatorDecision{choice}
		assert.Equal(t, want, r.Resolve(in, resolvedAt).Identity.Software[0].Support, after)
	}
}

func TestFamilyOfAnAcceptedModelIsNoSuggestion(t *testing.T) {
	family := hardwareReport("apple-iphone", "family", StrengthHint)
	choice := testInput(family)
	choice.Decisions = []OperatorDecision{selection("d1", testIPhone6, time.Hour)}
	for name, in := range map[string]*ResolverInput{
		"chosen": choice, "observed": testInput(family, hardwareReport(testIPhone6, "model", StrengthObserved)),
	} {
		r, _ := testResolver(t)
		got := r.Resolve(in, resolvedAt).Identity.Hardware
		assert.Equal(t, testIPhone6, *got.ProductID, name)
		assert.Equal(t, SuggestionsEmpty, got.SuggestionState, name)
		assert.Empty(t, got.Suggestions, name)
	}
}

func TestLaterPortStatesDoNotCount(t *testing.T) {
	r, _ := testResolver(t)
	report := softwareReport(testNginx, "source", Release{})
	in := testInput(report)
	in.Ports = []PortState{{Endpoint: report.Endpoint, Period: testPeriod, ClosedAt: resolvedAt.Add(time.Hour)}}
	assert.Len(t, r.Resolve(in, resolvedAt).Identity.Software, 1)
	assert.Empty(t, r.Resolve(in, resolvedAt.Add(time.Hour)).Identity.Software)
}

// A virtual host is no listener: what an import says about one does not open the port.
func TestVirtualHostReportOpensNoListener(t *testing.T) {
	r, _ := testResolver(t)
	report := softwareReport(testNginx, "import", Release{})
	choice := OperatorDecision{ID: "d1", Action: ActionSelect, Kind: productcatalog.Software,
		Scope: EndpointScope(report.Endpoint), Target: Target{ProductID: "plex"},
		DecidedAt: resolvedAt.Add(-3 * time.Hour)}
	for host, want := range map[string]DecisionState{"": DecisionLive, "www.example.test": DecisionInactive} {
		later := report
		later.VirtualHost = host
		in := testInput(later)
		in.Decisions = []OperatorDecision{choice}
		closed := resolvedAt.Add(-2 * time.Hour)
		in.Ports = []PortState{{Endpoint: report.Endpoint, Period: testPeriod, ClosedAt: closed}}
		got := r.Resolve(in, resolvedAt)
		assert.Equal(t, want, got.States["d1"], host)
		assert.True(t, slices.ContainsFunc(got.Identity.Software, func(a SoftwareAnswer) bool {
			return *a.ProductID == testNginx && a.Scope.VirtualHost == host
		}), "the report itself counts")
	}
}

// The brand behind a company is the last guess. It neither renews a choice nor stands
// in for a product that this installation describes itself.
func TestCompanyIsOnlyAGuess(t *testing.T) {
	const wiim = "wiim"
	r, _ := testResolver(t)
	company := hardwareReport("", "certificate", StrengthHint)
	company.IssuerBrand = wiim
	alone := r.Resolve(testInput(company), resolvedAt).Identity.Hardware
	require.Len(t, alone.Suggestions, 1)
	assert.Equal(t, StrengthHint, alone.Suggestions[0].Source)
	assert.Equal(t, "certificate", alone.Suggestions[0].Evidence.Source)

	private := hardwareReport(testIPhone6, "rule", StrengthPrivate)
	beside := r.Resolve(testInput(company, private), resolvedAt).Identity.Hardware
	require.Len(t, beside.Suggestions, 1)
	assert.Equal(t, testIPhone6, *beside.Suggestions[0].ProductID)

	chosen := testInput(company)
	chosen.Decisions = []OperatorDecision{selection("d1", wiim, defaultMaxAge)}
	assert.Equal(t, EvidenceStale, r.Resolve(chosen, resolvedAt).Identity.Hardware.Evidence.State)

	bundled := r.Products
	r.Products = func(id string) (ProductInfo, bool) {
		p, ok := bundled(id)
		p.Overridden = id == wiim
		return p, ok
	}
	assert.Nil(t, r.Resolve(testInput(company), resolvedAt).Identity.Hardware.Shown)
}

func TestReportsThatDoNotCount(t *testing.T) {
	base := hardwareReport(testIPhone6, "source", StrengthObserved)
	for name, change := range map[string]func(*Report, *HostFacts){
		"later than the cutoff":   func(r *Report, _ *HostFacts) { r.ObservedAt = resolvedAt.Add(time.Microsecond) },
		"expired":                 func(r *Report, _ *HostFacts) { r.ObservedAt = resolvedAt.Add(-defaultMaxAge) },
		"earlier period":          func(r *Report, _ *HostFacts) { r.Period-- },
		"another address":         func(r *Report, _ *HostFacts) { r.Address = "192.0.2.11" },
		"host without an address": func(r *Report, h *HostFacts) { h.Address, r.Address = "", "" },
		"software without endpoint": func(r *Report, _ *HostFacts) {
			r.Kind, r.Target.ProductID = productcatalog.Software, testNginx
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := testResolver(t)
			in := testInput(base)
			change(&in.Reports[0], &in.Host)
			got := r.Resolve(in, resolvedAt).Identity
			assert.Equal(t, AnswerUnidentified, got.Hardware.State)
			assert.Empty(t, got.Software)
		})
	}
	r, _ := testResolver(t)
	assert.Equal(t, AnswerAccepted, r.Resolve(testInput(base), resolvedAt).Identity.Hardware.State)
	r.Window = time.Hour
	assert.Equal(t, AnswerUnidentified, r.Resolve(testInput(base), resolvedAt).Identity.Hardware.State)
}

// One report can name several products. None of them is newer than the others.
func TestOneReportWithTwoProducts(t *testing.T) {
	a := hardwareReport(testIPhone6, "import", StrengthObserved)
	b := hardwareReport("apple-iphone-13", "import", StrengthObserved)
	a.ID, b.ID = "same", "same"
	r, _ := testResolver(t)
	got := r.Resolve(testInput(a, b), resolvedAt).Identity.Hardware
	assert.Equal(t, SuggestionsConflicting, got.SuggestionState)
	b.Target.ProductID = "apple-iphone"
	got = r.Resolve(testInput(a, b), resolvedAt).Identity.Hardware
	assert.Equal(t, AnswerAccepted, got.State)
	assert.Equal(t, testIPhone6, *got.ProductID)
}

// The pin that is left out of a detection still ends the rejection it replaced.
func TestDetectedOSIgnoresPinsButNotWhatTheyReplaced(t *testing.T) {
	os := func(id string, action DecisionAction, supersedes ...string) OperatorDecision {
		return OperatorDecision{ID: id, Action: action, Kind: productcatalog.OS, Scope: HostScope(),
			Target: Target{ProductID: testUbuntu}, DecidedAt: resolvedAt.Add(-time.Hour), Supersedes: supersedes}
	}
	report := hardwareReport(testUbuntu, "host-os", StrengthObserved)
	report.Kind, report.Release = productcatalog.OS, Release{Family: "Linux", Version: "24.04"}
	r, _ := testResolver(t)
	in := testInput(report)

	in.Decisions = []OperatorDecision{os("d1", ActionReject)}
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)

	in.Decisions = append(in.Decisions, os("d2", ActionSelect, "d1"))
	got := r.DetectedOS(in, resolvedAt)
	assert.Equal(t, AnswerAccepted, got.State)
	assert.Equal(t, SourceObserved, *got.Source)
	assert.Equal(t, "24.04", *got.Version)
	assert.Empty(t, got.DecisionIDs)
}

func TestProductInfoIsBundled(t *testing.T) {
	catalog, err := DefaultCatalog()
	require.NoError(t, err)
	got, ok := catalog.ProductInfo(testIPhone6)
	assert.True(t, ok)
	assert.Equal(t, ProductInfo{Model: true, Kind: productcatalog.Hardware, Name: "iPhone 6", Vendor: "Apple",
		Parent: "apple-iphone"}, got)
	_, ok = catalog.ProductInfo("no-such-product")
	assert.False(t, ok)
}

func TestDeviceEvidenceAndFindings(t *testing.T) {
	model := hardwareReport(testIPhone6, "mdns.device", StrengthDevice)
	name := hardwareReport("apple-iphone-15", "dns.reverse", StrengthDevice)
	name.ObservedAt = resolvedAt.Add(-2 * time.Hour)
	private := hardwareReport(testIPhone6, "local", StrengthPrivate)
	weak := hardwareReport(testIPhone6, "dns.reverse", StrengthHint)
	for _, tc := range []struct {
		name    string
		reports []Report
		want    int
	}{
		{"reviewed model", []Report{model}, 1},
		{"conflict", []Report{model, name}, 0},
		{"weak name", []Report{weak}, 0},
		{"local rule", []Report{private}, 0},
	} {
		r, assessed := testResolver(t)
		got := r.Findings(testInput(tc.reports...), resolvedAt, "example", nil)
		assert.Len(t, got, tc.want, tc.name)
		assert.Len(t, *assessed, tc.want, tc.name)
	}
}

func TestAcceptedWatchModelUsesClassifier(t *testing.T) {
	const product, model = "apple-watch", "Watch7,1"
	r, _ := testResolver(t)
	report := hardwareReport(product, mdnsDeviceSource, StrengthDevice)
	report.ReportedModel = model
	in := testInput(report)
	in.RoleSignals = &devicetype.Signals{
		MDNSModel: model, OpenPorts: []devicetype.Port{{Number: 62078, Protocol: "tcp"}},
	}
	got := r.Resolve(in, resolvedAt)
	require.Equal(t, AnswerAccepted, got.Identity.Hardware.State)
	require.Equal(t, nullable(product), got.Identity.Hardware.ProductID)
	require.NotNil(t, got.Established.Role)
	assert.Equal(t, devicetype.Wearable, got.Established.Role.Type)
	assert.Contains(t, got.Established.Role.Evidence, devicetype.Evidence{
		Source: devicetype.EvidenceMDNSModel, Detail: model, Points: 90,
	})
}

func TestSelectedIPadModelInheritsFamilyRole(t *testing.T) {
	const model = "sample-ipad-model"
	c, err := DefaultCatalog()
	require.NoError(t, err)
	modelInfo := productcatalog.Product{ID: model, Kind: productcatalog.Hardware, Name: "Example iPad model"}
	modelInfo.Relations.Parent = "apple-ipad"
	devices := &DeviceRecognition{
		byID:  map[string]*productcatalog.Product{model: &modelInfo, "apple-ipad": c.byID["apple-ipad"]},
		roles: map[string]devicetype.Type{"apple-ipad": devicetype.Tablet},
	}
	r := Resolver{Products: func(id string) (ProductInfo, bool) {
		if id == model {
			return ProductInfo{
				Kind: productcatalog.Hardware, Name: modelInfo.Name, Parent: "apple-ipad", Model: true,
			}, true
		}
		return c.ProductInfo(id)
	}}
	in := testInput()
	in.Decisions = []OperatorDecision{selection("ipad-selection", model, time.Hour)}
	in.ProductRole = devices.ProductRole
	in.RoleSignals = &devicetype.Signals{}
	got := r.Resolve(in, resolvedAt)
	require.NotNil(t, got.Established.Role)
	assert.Equal(t, devicetype.Tablet, got.Established.Role.Type)
	assert.Equal(t, []devicetype.Evidence{{Source: devicetype.EvidenceHardwareManual, Detail: model, Points: 90}},
		got.Established.Role.Evidence)
}
