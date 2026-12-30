package evidencerules

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

var observedAt = time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC)

func onHost(id string, signals Signals) Observation {
	return Observation{
		ID: id, Subject: identity.Subject{Scope: "local", HostID: "host-1"},
		ObservedAt: observedAt, Source: "test", Signals: signals,
	}
}

func onPort(id string, port int, signals Signals) Observation {
	o := onHost(id, signals)
	o.Subject.Address, o.Subject.Transport, o.Subject.Port = "192.0.2.10", "tcp", port
	return o
}

// openPort is an open TCP port that a scan found.
func openPort(id string, port int) Observation {
	return onPort(id, port, Signals{SignalPort: {PortSignal(port, "tcp")}})
}

func title(id string, port int, value string) Observation {
	return onPort(id, port, Signals{SignalHTTPTitle: {value}})
}

const syntheticCatalog = "../productcatalog/testdata/synthetic/catalog"

// syntheticBundle is the shared synthetic catalog with a few reviewed rules.
func syntheticBundle(t *testing.T) *bundle {
	t.Helper()
	products, err := productcatalog.Load(os.DirFS(syntheticCatalog))
	require.NoError(t, err)
	b, err := newBundle(products, syntheticRules())
	require.NoError(t, err)
	return b
}

func syntheticRules() fstest.MapFS {
	file := func(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }
	return fstest.MapFS{
		"rules/acme-reader.yaml": file("target: acme-reader\nprovenance: Synthetic.\n" +
			"rules: [{signal: http_title, operator: exact, pattern: ReaderPlus}]"),
		"rules/reader-agent.yaml": file("target: reader-agent\nprovenance: Synthetic.\n" +
			"rules: [{signal: http_title, operator: prefix, pattern: Reader Agent}]"),
		"shared/demo-stack.yaml": file("id: demo-stack\nkind: platform\nname: Demo stack\nprovenance: Synthetic.\n" +
			"products: [acme-reader, beta-reader]\n" +
			"rules: [{signal: http_title, operator: exact, pattern: Demo Stack}]"),
	}
}

func localCatalog(t *testing.T, b *bundle, admin, private []LocalRule) *Catalog {
	t.Helper()
	upper := applyLayer(b, nil, admin, SourceAdministrator, nil)
	require.Empty(t, upper.rejected)
	lower := applyLayer(b, upper.definitions, private, SourcePrivate, nil)
	require.Empty(t, lower.rejected)
	return newCatalog(b, lower.definitions)
}

func evaluate(t *testing.T, c *Catalog, observations ...Observation) (Result, []Answer) {
	t.Helper()
	result, err := c.Evaluate(observations)
	require.NoError(t, err)
	answers := result.Answers()
	return result, answers
}

func TestBundledRulesMatchPublicFixtures(t *testing.T) {
	catalog, err := LoadBundled()
	require.NoError(t, err)
	fixtures, err := readFixtures(fixtureFiles)
	require.NoError(t, err)
	reached := make(map[string]bool)
	for i := range fixtures {
		t.Run(fixtures[i].Name, func(t *testing.T) {
			assert.True(t, fixtures[i].matches(catalog))
		})
		for _, id := range fixtures[i].Suggested {
			reached[id] = true
		}
	}
	// A rule file alone could be shared or supporting evidence only.
	// Require a fixture that actually yields a suggestion for each target.
	for _, def := range catalog.definitions {
		if def.shared == nil {
			assert.True(t, reached[def.productID], "no positive fixture for %s", def.productID)
		}
	}
}

func wiimSample(t *testing.T) *bundle {
	t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	sample, err := os.ReadFile("testdata/wiim/rules/wiim-pro.yaml")
	require.NoError(t, err)
	shared, err := bundledRules.ReadFile("shared/linkplay.yaml")
	require.NoError(t, err)
	b, err := newBundle(catalog.Products(), fstest.MapFS{
		"rules/wiim-pro.yaml":  {Data: sample},
		"shared/linkplay.yaml": {Data: shared},
	})
	require.NoError(t, err)
	return b
}

func TestSyntheticWiiMSignalsAreTestOnly(t *testing.T) {
	fixtures, err := readFixtures(os.DirFS("testdata/wiim"))
	require.NoError(t, err)
	require.NotEmpty(t, fixtures)
	assert.True(t, checkFixtures(wiimSample(t).catalog, fixtures))
	production, err := LoadBundled()
	require.NoError(t, err)
	for _, signal := range []Signal{SignalHTTPServer, SignalTLSProduct} {
		_, answers := evaluate(t, production, onPort("sample", 443, Signals{signal: {"wiim-pro"}}))
		assert.Empty(t, answers)
	}
}

// The legacy definitions with rules, field by field.
func TestPortedLegacyRules(t *testing.T) {
	b, err := loadBundle()
	require.NoError(t, err)
	ported := make(map[string][]Rule)
	for i := range b.definitions {
		ported[b.definitions[i].id] = plainRules(b.definitions[i].rules)
	}
	for id, want := range map[string][]Rule{
		"synology-dsm": {{SignalOSText, OperatorContains, "Synology DiskStation"}},
		"esp-idf": {
			{SignalHTTPBody, OperatorExact, "Nothing matches the given URI"},
			{SignalHTTPServer, OperatorExact, "esp-idf"},
		},
		"linkplay": {
			{SignalHTTPServer, OperatorExact, "linkplay"}, {SignalTLSProduct, OperatorExact, "linkplay"},
		},
		"network-services": {{SignalServiceBanner, OperatorPrefix, "SSH-"}},
	} {
		assert.Subset(t, ported[id], want, "%s: a contribution may add rules", id)
	}

	catalog := newCatalog(b, nil)
	_, answers := evaluate(t, catalog, onHost("os", Signals{SignalOSText: {"Synology DiskStation DSM 7"}}))
	require.Len(t, answers, 1)
	assert.Equal(t, productcatalog.OS, answers[0].Kind)
	result, answers := evaluate(t, catalog, onPort("tls", 443, Signals{SignalTLSProduct: {"Linkplay"}}))
	assert.Empty(t, answers, "a platform suggests no brand or model")
	require.Len(t, result.Shared, 1)
	candidates := catalog.PlatformProducts(&result)
	require.Len(t, candidates, 1)
	assert.Equal(t, "wiim-pro", candidates[0].Product.ID)
}

func TestStoredValuesAreNormalized(t *testing.T) {
	signals := Signals{}
	signals.AddCertificateNames("WiiM Pro", []string{"wiim-pro.", "private.example", "WiiM Pro"})
	signals.AddHTTPHeaders([]byte(`{"Server":"Linkplay/4.2","X-Serial":"secret"}`))
	signals.AddHTTPHeaders([]byte(`{"Server":"nginx"}`))
	signals.AddHTTPHeaders([]byte(`not json`))
	assert.Equal(t, Signals{SignalTLSProduct: {"wiim-pro"}, SignalHTTPServer: {"linkplay"}}, signals)

	// Direct inputs get the same check, so a near miss supplies nothing.
	catalog, err := LoadBundled()
	require.NoError(t, err)
	for _, value := range []string{"wiim-pro-plus", "my wiim-pro", "wiim-pro\x00", "wiim-pro.example"} {
		result, _ := evaluate(t, catalog, onPort("tls", 443, Signals{SignalTLSProduct: {value}}))
		assert.Empty(t, result.Matches, value)
	}
}

func TestPrivateOverrideAndBundledOnTheSameEvidence(t *testing.T) {
	b := syntheticBundle(t)
	evidence := title("page", 80, "ReaderPlus")
	private := LocalRule{ID: "local-reader", YAML: productYAML("local-reader", "ReaderPlus")}
	version := b.entries["acme-reader"].Version
	override := LocalRule{
		ID: "local-site-reader", YAML: productYAML("local-site-reader", "ReaderPlus"),
		Override: &Override{TargetID: "acme-reader", TargetVersion: version},
	}
	suggested := func(c *Catalog) (id string, source Source) {
		_, answers := evaluate(t, c, evidence)
		require.Len(t, answers, 1)
		require.Equal(t, AnswerSuggested, answers[0].State)
		return answers[0].ProductID(), answers[0].Matches[0].Source
	}

	id, source := suggested(localCatalog(t, b, nil, nil))
	assert.Equal(t, "acme-reader", id)
	assert.Equal(t, SourceBundled, source)

	// A private rule never displaces the reviewed one, but the match is visible.
	catalog := localCatalog(t, b, nil, []LocalRule{private})
	id, source = suggested(catalog)
	assert.Equal(t, "acme-reader", id)
	assert.Equal(t, SourceBundled, source)
	result, _ := evaluate(t, catalog, evidence)
	require.Len(t, result.Matches, 2)
	assert.Equal(t, SourcePrivate, result.Matches[1].Source)

	// Only an override takes its place, in either layer.
	id, source = suggested(localCatalog(t, b, []LocalRule{override}, nil))
	assert.Equal(t, "local-site-reader", id)
	assert.Equal(t, SourceAdministrator, source)
	id, source = suggested(localCatalog(t, b, nil, []LocalRule{override}))
	assert.Equal(t, "local-site-reader", id)
	assert.Equal(t, SourcePrivate, source)

	// With all three, the override replaced the bundled match, and two local
	// rules that disagree suggest nothing.
	_, answers := evaluate(t, localCatalog(t, b, []LocalRule{override}, []LocalRule{private}), evidence)
	require.Len(t, answers, 1)
	assert.Equal(t, AnswerConflicting, answers[0].State)
	assert.Empty(t, answers[0].ProductID())
	require.Len(t, answers[0].Matches, 2)
	for _, match := range answers[0].Matches {
		assert.NotEqual(t, "acme-reader", match.ProductID)
	}
}

func TestLocalProductsInheritNothingBundled(t *testing.T) {
	bundled := wiimSample(t)
	override := LocalRule{
		ID: "local-wiim", YAML: productYAML("local-wiim", "Living Room"),
		Override: &Override{TargetID: "wiim-pro", TargetVersion: bundled.entries["wiim-pro"].Version},
	}
	catalog := localCatalog(t, bundled, nil, []LocalRule{override})

	entry, ok := catalog.Product("local-wiim")
	require.True(t, ok)
	assert.Equal(t, SourcePrivate, entry.Source)
	assert.Empty(t, entry.Product.Model)
	assert.Empty(t, entry.Product.Family)
	assert.Empty(t, entry.Product.Aliases)
	assert.Equal(t, productcatalog.Relations{}, entry.Product.Relations)
	assert.Equal(t, productcatalog.Source{Provider: "private"}, entry.Product.Source)
	assert.NotEqual(t, bundled.entries["wiim-pro"].Version, entry.Version)
	hints, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	assert.Empty(t, hints.Models("local-wiim"))
	assert.Empty(t, hints.Vendor("local-wiim"))

	original, ok := catalog.Product("wiim-pro")
	require.True(t, ok, "the reviewed product stays available for selection")
	assert.Equal(t, SourcePrivate, original.OverriddenBy)
	assert.Equal(t, bundled.entries["wiim-pro"].Product, original.Product)

	// The bundled signals no longer suggest the product, nor the local one.
	result, answers := evaluate(t, catalog, onPort("tls", 443, Signals{SignalTLSProduct: {"wiim-pro", "linkplay"}}))
	assert.Empty(t, answers)
	assert.Empty(t, catalog.PlatformProducts(&result))

	// Other catalogs from the same bundle are unaffected.
	_, answers = evaluate(t, newCatalog(bundled, nil), onPort("tls", 443, Signals{SignalTLSProduct: {"wiim-pro"}}))
	require.Len(t, answers, 1)
}

func TestMatchesAreNeverAccepted(t *testing.T) {
	// apple-iphone-6 has an ended lifecycle, so an accepted match would warn.
	bundled, err := loadBundle()
	require.NoError(t, err)
	catalog := localCatalog(t, bundled, nil, []LocalRule{{
		ID:   "local-old-phone",
		YAML: "target: apple-iphone-6\nrules: [{signal: hostname, operator: prefix, pattern: demo-phone}]",
	}})
	result, answers := evaluate(t, catalog, onHost("name", Signals{SignalHostname: {"demo-phone-1"}}))
	require.Len(t, answers, 1)
	assert.Equal(t, AnswerSuggested, answers[0].State)
	assert.Equal(t, SourcePrivate, answers[0].Matches[0].Source)
	assert.Equal(t, "apple-iphone-6", answers[0].ProductID())

	encoded, err := json.Marshal(map[string]any{"result": result, "answers": answers})
	require.NoError(t, err)
	for _, forbidden := range []string{"accepted", "support", "assessment", "end_of_life", "demo-phone-1"} {
		assert.NotContains(t, string(encoded), forbidden)
	}
}

func TestObservationsStaySeparate(t *testing.T) {
	b := syntheticBundle(t)
	catalog := localCatalog(t, b, nil, []LocalRule{{
		ID: "local-notes", YAML: "product: {kind: software, id: local-notes, name: Notes, vendor: Example}\n" +
			"rules: [{signal: http_title, operator: exact, pattern: Notes}]",
	}})
	agent, notes := title("a", 80, "Reader Agent 2"), title("b", 8080, "Notes")
	second := title("c", 8443, "Notes")
	second.Subject.VirtualHost = "Wiki.Example."
	result, answers := evaluate(t, catalog, agent, notes, second)
	require.Len(t, answers, 3)
	for i, want := range []struct {
		product, vhost string
		port           int
	}{{"reader-agent", "", 80}, {"local-notes", "", 8080}, {"local-notes", "wiki.example", 8443}} {
		assert.Equal(t, want.product, answers[i].ProductID())
		assert.Equal(t, want.port, answers[i].Subject.Port)
		assert.Equal(t, want.vhost, answers[i].Subject.VirtualHost)
		require.Len(t, answers[i].Matches[0].Evidence, 1)
	}
	assert.Equal(t, second.Subject, answers[2].Matches[0].Evidence[0].Subject, "evidence keeps the original endpoint")
	assert.Len(t, result.Matches, 3)

	// Half of a value on each of two ports is no match.
	result, _ = evaluate(t, catalog, title("a", 80, "Reader"), title("b", 81, "Agent"))
	assert.Empty(t, result.Matches)

	// Hardware belongs to the host, and each piece of evidence keeps its origin.
	older := title("old", 80, "ReaderPlus")
	older.ObservedAt = observedAt.Add(-time.Hour)
	result, answers = evaluate(t, catalog, older, title("new", 8080, "ReaderPlus"))
	require.Len(t, answers, 1)
	assert.Equal(t, identity.Subject{Scope: "local", HostID: "host-1"}, answers[0].Subject)
	require.Len(t, result.Matches[0].Evidence, 2)
	assert.Equal(t, "old", result.Matches[0].Evidence[0].ObservationID)
	assert.Equal(t, 8080, result.Matches[0].Evidence[1].Subject.Port)
	assert.Equal(t, observedAt, result.Matches[0].ObservedAt())
}

func TestInvalidObservationsAreRejected(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, nil)
	otherHost := title("b", 81, "ReaderPlus")
	otherHost.Subject.HostID = "host-2"
	noTime, noAddress, icmp := title("a", 80, "x"), title("a", 80, "x"), title("a", 80, "x")
	noTime.ObservedAt, noAddress.Subject.Address, icmp.Subject.Transport = time.Time{}, "", "icmp"
	noSource, noScope := title("a", 80, "x"), title("a", 80, "x")
	noSource.Source, noScope.Subject.Scope = "", ""
	many := onHost("a", Signals{SignalOSText: make([]string, maxObservationValues), SignalSNMPText: {"x"}})
	stray := onHost("a", nil)
	stray.Subject.VirtualHost = "wiki.example"
	for name, observations := range map[string][]Observation{
		"two hosts":               {title("a", 80, "x"), otherHost},
		"repeated ID":             {title("a", 80, "x"), title("a", 81, "x")},
		"title without a port":    {onHost("a", Signals{SignalHTTPTitle: {"ReaderPlus"}})},
		"hostname of an endpoint": {onPort("a", 80, Signals{SignalHostname: {"x"}})},
		"unknown signal":          {onHost("a", Signals{"uptime": {"x"}})},
		"no time":                 {noTime},
		"no source":               {noSource},
		"no scope":                {noScope},
		"negative port":           {title("a", -1, "x")},
		"port out of range":       {title("a", maxPort+1, "x")},
		"long value":              {title("a", 80, strings.Repeat("x", maxValueBytes+1))},
		"many values":             {many},
		"no address":              {noAddress},
		"transport":               {icmp},
		"route without a port":    {stray},
		"another port":            {onPort("a", 80, Signals{SignalPort: {"9100/tcp"}})},
		"two ports":               {onPort("a", 80, Signals{SignalPort: {"80/tcp", "81/tcp"}})},
		"port of a host":          {onHost("a", Signals{SignalPort: {"80/tcp"}})},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := catalog.Evaluate(observations)
			require.Error(t, err)
			assert.Empty(t, result.Matches)
		})
	}
}

func TestSharedEvidenceSuggestsNothing(t *testing.T) {
	b := syntheticBundle(t)
	catalog := localCatalog(t, b, nil, []LocalRule{
		{ID: "local-demo", YAML: productYAML("local-demo", "Demo Stack")},
		{ID: "local-stack", YAML: platformYAML("local-stack", "ReaderPlus", "")},
	})
	result, answers := evaluate(t, catalog, title("a", 80, "Demo Stack"))
	assert.Empty(t, answers)
	require.Len(t, result.Candidates, 1, "the author can see why the rule suggests nothing")
	assert.Equal(t, "local-demo", result.Candidates[0].ProductID)
	require.Len(t, result.Shared, 1)
	assert.Equal(t, []string{"acme-reader", "beta-reader"}, productIDs(catalog.PlatformProducts(&result)))

	// A local platform is reported, but cannot mute a reviewed rule.
	result, answers = evaluate(t, catalog, title("a", 80, "ReaderPlus"))
	require.Len(t, answers, 1)
	assert.Equal(t, "acme-reader", answers[0].ProductID())
	require.Len(t, result.Shared, 1)
	assert.Equal(t, SourcePrivate, result.Shared[0].Source)
	assert.Empty(t, catalog.PlatformProducts(&result), "hardware is already suggested")
}

func TestPlatformsMuteOnlyTheirOwnAndLowerLayers(t *testing.T) {
	b := syntheticBundle(t)
	site := LocalRule{ID: "local-site", YAML: productYAML("local-site", "Site Panel")}
	mine := LocalRule{ID: "local-mine", YAML: productYAML("local-mine", "Site Panel")}
	platform := LocalRule{ID: "local-stack", YAML: platformYAML("local-stack", "Site Panel", "acme-speaker")}

	catalog := localCatalog(t, b, []LocalRule{site}, []LocalRule{mine, platform})
	result, answers := evaluate(t, catalog, title("a", 80, "Site Panel"))
	require.Len(t, answers, 1)
	assert.Equal(t, "local-site", answers[0].ProductID(), "a private platform cannot mute an administrator rule")
	require.Len(t, result.Candidates, 1)
	assert.Equal(t, "local-mine", result.Candidates[0].ProductID)

	_, answers = evaluate(t, localCatalog(t, b, []LocalRule{site, platform}, []LocalRule{mine}),
		title("a", 80, "Site Panel"))
	assert.Empty(t, answers)

	// The link to a reviewed product stays marked as private.
	catalog = localCatalog(t, b, nil, []LocalRule{platform})
	result, _ = evaluate(t, catalog, title("a", 80, "Site Panel"))
	products := catalog.PlatformProducts(&result)
	require.Len(t, products, 1)
	assert.Equal(t, SourceBundled, products[0].Source)
	assert.Equal(t, SourcePrivate, products[0].PlatformSource)
	assert.Equal(t, "local-stack", products[0].PlatformID)

	// A reviewed link to the same product takes its place.
	both := LocalRule{ID: "local-stack", YAML: platformYAML("local-stack", "Demo Stack", "acme-reader")}
	catalog = localCatalog(t, b, nil, []LocalRule{both})
	result, _ = evaluate(t, catalog, title("a", 80, "Demo Stack"))
	products = catalog.PlatformProducts(&result)
	require.Len(t, products, 2)
	assert.Equal(t, "demo-stack", products[0].PlatformID)
	assert.Equal(t, SourceBundled, products[0].PlatformSource)
}

func TestModelTakesPrecedenceOverItsFamily(t *testing.T) {
	named := func(id, target, operator, name string) LocalRule {
		return LocalRule{ID: id, YAML: "target: " + target +
			"\nrules: [{signal: hostname, operator: " + operator + ", pattern: " + name + "}]"}
	}
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{
		named("local-family", "acme", "prefix", "demo"),
		named("local-model", "acme-speaker", "exact", "demo-2"),
		named("local-other", "beta-speaker", "exact", "demo-3"),
	})
	for name, want := range map[string]string{"demo-1": "acme", "demo-2": "acme-speaker", "demo-3": ""} {
		_, answers := evaluate(t, catalog, onHost("a", Signals{SignalHostname: {name}}))
		require.Len(t, answers, 1, name)
		assert.Equal(t, want, answers[0].ProductID(), name)
		assert.Equal(t, want == "", answers[0].State == AnswerConflicting, name)
	}
}

func TestEmptyResultEncodesLists(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, nil)
	result, answers := evaluate(t, catalog)
	data, err := json.Marshal([]any{result, answers, catalog.PlatformProducts(&result)})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"matches":[],"candidates":[],"shared":[]},[],[]]`, string(data))
}

func TestInvalidBundledRules(t *testing.T) {
	products, err := productcatalog.Load(os.DirFS("../productcatalog/testdata/synthetic/catalog"))
	require.NoError(t, err)
	rule := func(signal, operator, pattern string) string {
		return "target: acme\nprovenance: Test\nrules: [{signal: " + signal + ", operator: " + operator +
			", pattern: '" + pattern + "'}]"
	}
	noProvenance := strings.Replace(rule("http_title", "exact", "A"), "provenance: Test\n", "", 1)
	for name, file := range map[string][2]string{
		"unknown target":     {"rules/nothing.yaml", "target: nothing\nprovenance: x\nrules: [{}]"},
		"wrong file name":    {"rules/beta.yaml", rule("http_title", "exact", "Acme")},
		"local evidence":     {"rules/acme.yaml", rule("hostname", "exact", "acme")},
		"weak evidence":      {"rules/acme.yaml", rule("port", "exact", "80/tcp")},
		"body text":          {"rules/acme.yaml", rule("http_body", "exact", "Acme")},
		"unknown operator":   {"rules/acme.yaml", rule("http_title", "similar", "Acme")},
		"unknown token":      {"rules/acme.yaml", rule("http_server", "exact", "nginx")},
		"matches everything": {"rules/acme.yaml", rule("http_title", "regex", ".*")},
		"bad expression":     {"rules/acme.yaml", rule("http_title", "regex", "[")},
		"weight":             {"rules/acme.yaml", "target: acme\nprovenance: x\nrules: [{weight: 100}]"},
		"no provenance":      {"rules/acme.yaml", noProvenance},
		"no rules":           {"rules/acme.yaml", "target: acme\nprovenance: x"},
		"unknown kind":       {"shared/x.yaml", "id: x\nkind: brand\nname: X\nprovenance: x\nrules: [{}]"},
		"unknown product": {"shared/x.yaml",
			"id: x\nkind: platform\nname: X\nprovenance: x\nproducts: [nothing]\nrules: [{}]"},
		"other directory": {"other/x.yaml", "id: x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newBundle(products, fstest.MapFS{file[0]: {Data: []byte(file[1])}})
			require.Error(t, err)
		})
	}
	_, err = newBundle([]productcatalog.Product{{ID: "local-demo"}}, fstest.MapFS{})
	require.ErrorContains(t, err, "local prefix")
}

func productIDs(entries []PlatformProduct) []string {
	ids := make([]string, 0, len(entries))
	for i := range entries {
		ids = append(ids, entries[i].Product.ID)
	}
	return ids
}

func TestRuleOperators(t *testing.T) {
	for _, tc := range []struct {
		operator       Operator
		pattern        string
		match, nearest string
	}{
		{OperatorExact, "Lab Panel", " Lab Panel ", "Lab Panel 2"},
		{OperatorPrefix, "Lab ", "Lab Panel", "My Lab Panel"},
		{OperatorContains, "Panel", "My Lab Panel 2", "my lab panel"},
		{OperatorRegex, `(?i)^lab panel \d+$`, "Lab Panel 12", "Lab Panel x"},
	} {
		catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-a", YAML: "target: acme\n" +
			"rules: [{signal: http_title, operator: " + string(tc.operator) + ", pattern: '" + tc.pattern + "'}]"}})
		result, _ := evaluate(t, catalog, title("a", 80, tc.match))
		assert.Len(t, result.Matches, 1, tc.operator)
		result, _ = evaluate(t, catalog, title("a", 80, tc.nearest))
		assert.Empty(t, result.Matches, tc.operator)
	}
}

// A service name in front of a banner does not hide that its text is shared.
func TestSharedEvidenceMatchesTheRawBanner(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{
		{ID: "local-shell", YAML: `
product: {kind: software, id: local-shell, name: Lab shell, vendor: Example Labs}
rules: [{signal: service_banner, operator: contains, pattern: LabShell}]`},
		{ID: "local-greeting", YAML: `
generic: {id: local-greeting, name: Greeting}
rules: [{signal: service_banner, operator: prefix, pattern: HELLO}]`},
	})
	read := func(value, raw string) Observation {
		o := onPort("read", 22, Signals{SignalServiceBanner: {value}})
		o.RawBanner = raw
		return o
	}
	_, answers := evaluate(t, catalog, read("lab 2 LabShell HELLO", "LabShell HELLO"))
	assert.Len(t, answers, 1, "the raw banner does not start with the shared text")
	result, answers := evaluate(t, catalog, read("lab 2 HELLO LabShell", "HELLO LabShell"))
	assert.Empty(t, answers)
	assert.Len(t, result.Candidates, 1)
	assert.Len(t, result.Shared, 1)

	_, err := catalog.Evaluate([]Observation{read("x", strings.Repeat("x", maxValueBytes+1))})
	require.Error(t, err)
}

// What was cut off could tell another product.
func TestExactRulesNeedTheWholeValue(t *testing.T) {
	for _, tc := range []struct {
		operator Operator
		found    bool
	}{{OperatorExact, false}, {OperatorPrefix, true}, {OperatorContains, true}, {OperatorRegex, true}} {
		catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-player", YAML: fmt.Sprintf(`
product: {kind: hardware, id: local-player, name: Lab player, vendor: Example Labs}
rules: [{signal: http_title, operator: %s, pattern: Lab player}]`, tc.operator)}})
		whole := title("read", 80, "Lab player")
		assert.Equal(t, "local-player", suggestion(t, catalog, "Lab player"), tc.operator)
		whole.Cut = []Signal{SignalServiceBanner}
		_, answers := evaluate(t, catalog, whole)
		assert.Len(t, answers, 1, "another value of the read was cut")
		whole.Cut = []Signal{SignalHTTPTitle}
		_, answers = evaluate(t, catalog, whole)
		assert.Equal(t, tc.found, len(answers) == 1, tc.operator)
	}
}

// Cancel deterministically during one pass over the values of a single host.
type cancelDuringMatch struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelDuringMatch) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCancelDuringRuleMatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	values := make([]string, maxObservationValues)
	for i := range values {
		values[i] = fmt.Sprintf("sensor-%d", i)
	}
	catalog := syntheticBundle(t).catalog
	// One validation, one conversion, then repeated checks in the first rule.
	countdown := &cancelDuringMatch{ctx, cancel, 4}
	result, err := catalog.EvaluateContext(countdown, []Observation{onHost("dns", Signals{SignalHostname: values})})
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, result.Matches)
}
