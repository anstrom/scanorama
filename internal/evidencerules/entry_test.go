package evidencerules

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func productYAML(id, pattern string) string {
	return fmt.Sprintf("product:\n  kind: hardware\n  id: %s\n  name: Product %s\n  vendor: Example Labs\n"+
		"rules:\n  - {signal: http_title, operator: exact, pattern: %q}\n", id, id, pattern)
}

func platformYAML(id, pattern, products string) string {
	return fmt.Sprintf("platform: {id: %s, name: Local platform, products: [%s]}\n"+
		"rules: [{signal: http_title, operator: exact, pattern: %q}]\n", id, products, pattern)
}

func localProduct(id, pattern string) LocalRule {
	return LocalRule{ID: id, YAML: productYAML(id, pattern)}
}

func overrideReader(t *testing.T, id, pattern string) LocalRule {
	t.Helper()
	rule := localProduct(id, pattern)
	rule.Override = &Override{
		TargetID: "acme-reader", TargetVersion: syntheticBundle(t).entries["acme-reader"].Version,
	}
	return rule
}

func suggestion(t *testing.T, c *Catalog, pageTitle string) string {
	t.Helper()
	_, answers := evaluate(t, c, title("page", 80, pageTitle))
	if len(answers) == 0 {
		return ""
	}
	return answers[0].ProductID()
}

func targetYAML(id string) string {
	return "target: " + id + "\nrules: [{signal: http_title, operator: exact, pattern: Target}]"
}

const siteCamera = `product: {kind: hardware, id: local-camera, name: Site camera, vendor: Example Labs}
rules:
  - {signal: http_title, operator: exact, pattern: Camera}
  - {signal: mac_vendor, operator: contains, pattern: Example}
  - {signal: os_family, operator: exact, pattern: Linux}
  - {signal: os_class, operator: exact, pattern: webcam}
  - {signal: port, operator: exact, pattern: 554/tcp}
  - {signal: port_category, operator: exact, pattern: media}
`

func TestSupportingEvidence(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-camera", YAML: siteCamera}})
	host := onHost("host", Signals{
		SignalMACVendor: {"Example Labs"}, SignalOSFamily: {"Linux"}, SignalOSClass: {"webcam"},
	})
	stream := openPort("stream", 554)
	stream.Signals[SignalPortCategory] = []string{"media"}
	host.ObservedAt = observedAt.Add(1)

	// All of it together identifies nothing.
	result, answers := evaluate(t, catalog, host, stream)
	assert.Empty(t, answers)
	assert.Empty(t, result.Matches)
	require.Len(t, result.Candidates, 1)
	assert.Equal(t, "local-camera", result.Candidates[0].ProductID)
	assert.Len(t, result.Candidates[0].Evidence, 5)
	assert.Zero(t, result.Candidates[0].ObservedAt())

	// Next to a title it is listed, but neither its time nor its number counts.
	result, answers = evaluate(t, catalog, host, stream, title("page", 80, "Camera"))
	require.Len(t, answers, 1)
	assert.Equal(t, AnswerSuggested, answers[0].State)
	assert.Empty(t, result.Candidates)
	require.Len(t, answers[0].Matches[0].Evidence, 6)
	assert.Equal(t, observedAt, answers[0].Matches[0].ObservedAt())
	supporting := 0
	for _, evidence := range answers[0].Matches[0].Evidence {
		if evidence.Supporting {
			supporting++
		}
	}
	assert.Equal(t, 5, supporting)
}

func TestSupportingEvidenceOfSoftware(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-wiki", YAML: `
product: {kind: software, id: local-wiki, name: Wiki, vendor: Example Labs}
rules:
  - {signal: http_title, operator: exact, pattern: Wiki}
  - {signal: mac_vendor, operator: exact, pattern: Example}
  - {signal: port, operator: regex, pattern: "^80(80|81)/tcp$"}`}})
	vendor := onHost("host", Signals{SignalMACVendor: {"Example"}})
	page := title("page", 8080, "Wiki")
	other := openPort("other", 8081)
	result, answers := evaluate(t, catalog, vendor, page, other)
	require.Len(t, answers, 1, "a port alone does not suggest software on it")
	assert.Equal(t, 8080, answers[0].Subject.Port)
	assert.Len(t, answers[0].Matches[0].Evidence, 2, "the host's vendor supports the endpoint")
	assert.Empty(t, result.Candidates)

	result, answers = evaluate(t, catalog, vendor, other)
	assert.Empty(t, answers)
	require.Len(t, result.Candidates, 1)
	assert.Equal(t, 8081, result.Candidates[0].Subject.Port)
}

// A port counts as open only if a scan found it so, not because of a value read
// from it.
func TestPortOfAnObservation(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-camera", YAML: siteCamera}})
	result, _ := evaluate(t, catalog, onPort("read", 554, Signals{SignalServiceBanner: {"RTSP/1.0"}}))
	assert.Empty(t, result.Candidates)
	stream := openPort("stream", 554)
	result, _ = evaluate(t, catalog, stream)
	require.Len(t, result.Candidates, 1)
	evidence := result.Candidates[0].Evidence
	require.Len(t, evidence, 1)
	assert.Equal(t, SignalPort, evidence[0].Signal)
	assert.Equal(t, "554/tcp", evidence[0].Value)
	stream.Subject.Transport, stream.Signals = "udp", Signals{SignalPort: {"554/udp"}}
	result, _ = evaluate(t, catalog, stream, title("page", 80, "x"), onHost("host", nil))
	assert.Empty(t, result.Candidates)
}

func TestSoftwareNeedsAnEndpoint(t *testing.T) {
	catalog := localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-wiki", YAML: `
product: {kind: software, id: local-wiki, name: Wiki, vendor: Example Labs}
rules:
  - {signal: hostname, operator: prefix, pattern: wiki}
  - {signal: os_text, operator: contains, pattern: Wiki}
  - {signal: port, operator: exact, pattern: 8080/tcp}
  - {signal: http_title, operator: exact, pattern: Wiki}`}})
	host := onHost("host", Signals{SignalHostname: {"wiki-1"}, SignalOSText: {"Wiki appliance"}})
	host.ObservedAt = observedAt.Add(1)
	for _, observations := range [][]Observation{{host}, {host, openPort("open", 8080)}} {
		result, answers := evaluate(t, catalog, observations...)
		assert.Empty(t, answers, "the host does not say where the software runs")
		assert.Empty(t, result.Matches)
		require.Len(t, result.Candidates, 1)
	}
	_, answers := evaluate(t, catalog, host, title("page", 80, "Wiki"))
	require.Len(t, answers, 1)
	assert.Equal(t, 80, answers[0].Subject.Port)
	assert.Len(t, answers[0].Matches[0].Evidence, 3, "the host still supports it")
	assert.Equal(t, observedAt, answers[0].Matches[0].ObservedAt())
}

func TestRejectedOverrideReplacesNothing(t *testing.T) {
	b := syntheticBundle(t)
	broken := overrideReader(t, "local-broken", "Broken")
	broken.YAML += "platforms: [nothing]\n"
	valid := overrideReader(t, "local-valid", "Valid")
	target := LocalRule{ID: "local-more", YAML: targetYAML("acme-reader")}
	uses := LocalRule{ID: "local-stack", YAML: platformYAML("local-stack", "x", "acme-reader")}
	named := localProduct("local-named", "Named")
	named.YAML = strings.Replace(named.YAML, "Product local-named", "Product local-broken", 1)
	for name, rules := range map[string][]LocalRule{
		"rule for the product": {broken, target},
		"rule before it":       {target, broken},
		"valid override":       {broken, valid},
		"same name":            {broken, named},
		"platform":             {broken, uses},
	} {
		result := applyLayer(b, nil, rules, SourcePrivate, nil)
		require.Len(t, result.rejected, 1, name)
		assert.Equal(t, broken.ID, result.rejected[0].rule.ID, name)
		require.Len(t, result.definitions, 1, name)
	}
	// What refers to an entry recovers with it, once.
	more := LocalRule{ID: "local-more", YAML: targetYAML("local-valid")}
	stack := LocalRule{ID: "local-stack", YAML: platformYAML("local-stack", "x", "local-valid")}
	for _, rules := range [][]LocalRule{{broken, valid, more, stack}, {stack, more, broken, valid}} {
		result := applyLayer(b, nil, rules, SourcePrivate, nil)
		require.Len(t, result.rejected, 1)
		assert.Equal(t, broken.ID, result.rejected[0].rule.ID)
		assert.Len(t, result.definitions, 3)
	}

	result := applyLayer(b, nil, []LocalRule{broken, target}, SourcePrivate, nil)
	catalog := newCatalog(b, result.definitions)
	assert.Equal(t, "acme-reader", suggestion(t, catalog, "ReaderPlus"))
	assert.Equal(t, "acme-reader", suggestion(t, catalog, "Target"))
}

func TestSharedEvidenceNeedsItsID(t *testing.T) {
	for _, yaml := range []string{
		"platform: {name: Local platform, products: [acme-reader]}",
		"generic: {name: Common}\nrules: [{signal: http_title, operator: exact, pattern: x}]",
	} {
		_, err := decodeEntry(&LocalRule{ID: "local-stack", YAML: yaml}, SourcePrivate)
		require.ErrorIs(t, err, errProductID, yaml)
	}
}

func TestBundledRulesCannotUseSupportingEvidence(t *testing.T) {
	for signal, policy := range signalPolicies {
		_, err := compileRule(Rule{signal, OperatorPrefix, "wiim"}, SourceBundled, false)
		assert.Equal(t, policy.localOnly || policy.sharedOnly, err != nil, signal)
		assert.False(t, policy.supporting && !policy.localOnly, signal)
	}
}

func TestModelChoicesOfALocalProduct(t *testing.T) {
	entry := func(product, models string) LocalRule {
		return LocalRule{ID: "local-radio", YAML: "product: {kind: hardware, id: local-radio, name: Radio, " +
			"vendor: Example" + product + "}\nmodels: [" + models + "]"}
	}
	b := syntheticBundle(t)
	catalog := localCatalog(t, b, nil, []LocalRule{entry("", "R1, R2 Pro")})
	product, ok := catalog.Product("local-radio")
	require.True(t, ok)
	assert.Equal(t, []string{"R1", "R2 Pro"}, product.Models)
	assert.Empty(t, product.Product.Model)
	for _, model := range product.Models {
		_, bundled := catalog.Product(model)
		assert.False(t, bundled, "a choice is a label, not a product")
	}
	product.Models[0] = "changed"
	again, _ := catalog.Product("local-radio")
	assert.Equal(t, "R1", again.Models[0], "callers get a copy")
	other, _ := localCatalog(t, b, nil, []LocalRule{entry("", "R1")}).Product("local-radio")
	assert.NotEqual(t, other.Version, product.Version)

	many := make([]string, 0, maxModels+1)
	for i := range maxModels + 1 {
		many = append(many, fmt.Sprintf("M%d", i))
	}
	for name, rule := range map[string]LocalRule{
		"with a model":  entry(", model: R1", "R1"),
		"repeated":      entry("", "R1, ' r1'"),
		"case":          entry("", "R1, r1"),
		"blank":         entry("", "' '"),
		"long":          entry("", strings.Repeat("x", maxModelLength+1)),
		"many":          entry("", strings.Join(many, ", ")),
		"software":      {ID: "local-radio", YAML: strings.Replace(entry("", "R1").YAML, "hardware", "software", 1)},
		"without entry": {ID: "local-radio", YAML: targetYAML("acme") + "\nmodels: [R1]"},
	} {
		_, err := decodeEntry(&rule, SourcePrivate)
		require.ErrorIs(t, err, errModels, name)
	}
}

func TestProductsNameTheirPlatform(t *testing.T) {
	b := syntheticBundle(t)
	entry := func(id, platforms string) LocalRule {
		return LocalRule{ID: id, YAML: "product: {kind: hardware, id: " + id + ", name: " + id +
			", vendor: Example}\nplatforms: [" + platforms + "]"}
	}
	// A platform without rules only groups products, and reports nothing.
	plain := LocalRule{ID: "local-plain", YAML: "platform: {id: local-plain, name: Plain}"}
	catalog := localCatalog(t, b, nil, []LocalRule{entry("local-player", "demo-stack, local-plain"), plain})
	result, answers := evaluate(t, catalog, title("a", 80, "Demo Stack"))
	assert.Empty(t, answers)
	require.Len(t, result.Shared, 1)
	products := catalog.PlatformProducts(&result)
	assert.Equal(t, []string{"acme-reader", "beta-reader", "local-player"}, productIDs(products))
	assert.Equal(t, SourcePrivate, products[2].PlatformSource)
	assert.Equal(t, "demo-stack", products[2].PlatformID)

	target := LocalRule{ID: "local-a", YAML: targetYAML("acme") + "\nplatforms: [demo-stack]"}
	for name, tc := range map[string]struct {
		rules []LocalRule
		want  []string
	}{
		"unknown":       {[]LocalRule{entry("local-a", "nothing")}, []string{"local-a"}},
		"not a product": {[]LocalRule{target}, []string{"local-a"}},
		"a product":     {[]LocalRule{entry("local-a", "acme")}, []string{"local-a"}},
		"chain": {[]LocalRule{
			{ID: "local-c", YAML: targetYAML("local-b")}, entry("local-b", "local-a"),
			{ID: "local-a", YAML: platformYAML("local-a", "x", "nothing")},
		}, []string{"local-c", "local-b", "local-a"}},
	} {
		rejected := applyLayer(b, nil, tc.rules, SourcePrivate, nil).rejected
		ids := make([]string, 0, len(rejected))
		for _, r := range rejected {
			ids = append(ids, r.rule.ID)
		}
		assert.Equal(t, tc.want, ids, name)
	}
}

func TestPrivateGenericRuleMutesOnlyPrivateRules(t *testing.T) {
	b := syntheticBundle(t)
	generic := LocalRule{ID: "local-common", YAML: `
generic: {id: local-common, name: Common titles}
rules:
  - {signal: http_title, operator: regex, pattern: "^(Setup|ReaderPlus|Site)$"}`}
	catalog := localCatalog(t, b, []LocalRule{localProduct("local-site", "Site")},
		[]LocalRule{generic, localProduct("local-setup", "Setup"), localProduct("local-mine", "Site")})
	for pageTitle, want := range map[string]string{
		"Setup": "", "ReaderPlus": "acme-reader", "Site": "local-site",
	} {
		result, answers := evaluate(t, catalog, title("a", 80, pageTitle))
		if want == "" {
			assert.Empty(t, answers)
			require.Len(t, result.Candidates, 1)
			assert.True(t, result.Candidates[0].Evidence[0].Shared)
		} else {
			require.Len(t, answers, 1, pageTitle)
			assert.Equal(t, want, answers[0].ProductID())
		}
		require.Len(t, result.Shared, 1)
		assert.Equal(t, SharedGeneric, result.Shared[0].Kind)
		assert.Empty(t, catalog.PlatformProducts(&result))
	}
	for name, yaml := range map[string]string{
		"without rules": "generic: {id: local-common, name: Common}",
		"products":      strings.Replace(generic.YAML, "titles", "titles, products: [acme]", 1),
		"without name":  strings.Replace(generic.YAML, "Common titles", "''", 1),
		"other ID":      strings.Replace(generic.YAML, "id: local-common", "id: local-x", 1),
	} {
		_, err := decodeEntry(&LocalRule{ID: "local-common", YAML: yaml}, SourcePrivate)
		require.Error(t, err, name)
	}
}

func TestNamesAreUniqueAcrossLayers(t *testing.T) {
	b := syntheticBundle(t)
	entry := func(id, name, vendor string, aliases ...string) LocalRule {
		return LocalRule{ID: id, YAML: fmt.Sprintf("product: {kind: os, id: %s, name: %q, vendor: %s, aliases: [%s]}",
			id, name, vendor, strings.Join(aliases, ", "))}
	}
	version := b.entries["reader-os"].Version
	override := entry("local-os", "Reader OS", "Acme", "ReaderOS")
	override.Override = &Override{TargetID: "reader-os", TargetVersion: version}
	redirect := entry("local-os", "My OS", "Acme", "reader-os")
	redirect.Override = override.Override
	admin := []LocalRule{entry("local-site", "Site OS", "Example", "SiteOS")}
	for name, tc := range map[string]struct {
		rule     LocalRule
		conflict bool
	}{
		"bundled name as alias":           {entry("local-a", "A", "Example", "' READER os '"), true},
		"bundled alias as alias":          {entry("local-a", "A", "Example", "readeros"), true},
		"bundled alias as name":           {entry("local-a", " readerOS ", "Example"), true},
		"bundled ID of any kind as alias": {entry("local-a", "A", "Example", "ACME-Reader"), true},
		"bundled product again":           {entry("local-a", "reader os", "ACME"), true},
		"administrator name as alias":     {entry("local-a", "A", "Example", "site os"), true},
		"administrator alias as name":     {entry("local-a", "SITEOS", "Other"), true},
		"own name as alias":               {entry("local-a", "A", "Example", "a"), true},
		"own alias twice":                 {entry("local-a", "A", "Example", "b, B"), true},
		"override redirects the ID":       {redirect, true},
		"name of another vendor":          {entry("local-a", "Reader OS", "Example"), false},
		"name of another kind":            {entry("local-a", "Reader Agent", "Acme"), false},
		"override keeps the name":         {override, false},
	} {
		upper := applyLayer(b, nil, admin, SourceAdministrator, nil)
		require.Empty(t, upper.rejected)
		rejected := applyLayer(b, upper.definitions, []LocalRule{tc.rule}, SourcePrivate, nil).rejected
		require.Equal(t, tc.conflict, len(rejected) == 1, name)
		if tc.conflict {
			assert.Contains(t, rejected[0].err.Error(), "already belongs", name)
		}
	}
	// Within a layer, the first one counts. In the administrator layer, both fail.
	twice := []LocalRule{entry("local-a", "A", "Example", "x"), entry("local-b", "B", "Example", "X")}
	rejected := applyLayer(b, nil, twice, SourcePrivate, nil).rejected
	require.Len(t, rejected, 1)
	assert.Equal(t, "local-b", rejected[0].rule.ID)
}

func TestEntryLimits(t *testing.T) {
	rules := func(count int, operator, pattern string) LocalRule {
		var yaml strings.Builder
		yaml.WriteString("target: acme\nrules:\n")
		for i := range count {
			fmt.Fprintf(&yaml, "  - {signal: http_title, operator: %s, pattern: '%s%d'}\n", operator, pattern, i)
		}
		return LocalRule{ID: "local-a", YAML: yaml.String()}
	}
	for name, tc := range map[string]struct {
		rule LocalRule
		want error
	}{
		"rules":      {rules(maxEntryRules+1, "exact", "x"), errRuleLimits},
		"pattern":    {rules(1, "exact", strings.Repeat("x", maxPatternBytes)), errRuleLimits},
		"expression": {rules(1, "regex", "(a?){900}(b?){100}"), errRuleLimits},
		"size":       {LocalRule{ID: "local-a", YAML: strings.Repeat("#", maxEntryBytes)}, errEntrySize},
		"ID":         {LocalRule{ID: LocalPrefix + strings.Repeat("a", maxEntryBytes)}, errEntrySize},
		"override":   {LocalRule{Override: &Override{TargetID: strings.Repeat("a", maxEntryBytes+1)}}, errEntrySize},
	} {
		_, err := decodeEntry(&tc.rule, SourcePrivate)
		require.ErrorIs(t, err, tc.want, name)
		assert.Equal(t, tc.want.Error(), entryReason(err), name)
	}
	allowed := rules(maxEntryRules, "regex", `(?i)^[a-z]{1,30}-\d{2,8}$|`)
	layer := make([]LocalRule, 0, maxExpressions/maxEntryRules+1)
	for i := range cap(layer) {
		allowed.ID = fmt.Sprintf("local-%d", i)
		layer = append(layer, allowed)
	}
	over := layer[len(layer)-1]
	literal, one := rules(1, "exact", "x"), rules(1, "regex", "x")
	literal.ID, one.ID = "local-literal", "local-one"
	rejected := applyLayer(syntheticBundle(t), nil, append(layer, literal, one), SourcePrivate, nil).rejected
	require.Len(t, rejected, 2, "an entry without expressions fits")
	assert.Equal(t, over.ID, rejected[0].rule.ID)
	assert.Equal(t, one.ID, rejected[1].rule.ID)
	require.ErrorIs(t, rejected[0].err, errExpressions)

	// An entry that has no effect uses nothing.
	layer[0].YAML = strings.Replace(layer[0].YAML, "target: acme", "target: missing", 1)
	rejected = applyLayer(syntheticBundle(t), nil, layer, SourcePrivate, nil).rejected
	require.Len(t, rejected, 1)
	assert.Equal(t, layer[0].ID, rejected[0].rule.ID)
}

func TestRulesHashCoversKindsAndLinks(t *testing.T) {
	hash := func(yaml string) string {
		return localCatalog(t, syntheticBundle(t), nil, []LocalRule{{ID: "local-a", YAML: yaml}}).RulesHash()
	}
	product, platform := productYAML("local-a", "A"), platformYAML("local-a", "A", "")
	assert.NotEqual(t, hash(product), hash(strings.Replace(product, "hardware", "os", 1)))
	assert.NotEqual(t, hash(product), hash(product+"platforms: [demo-stack]"))
	assert.NotEqual(t, hash(platform), hash(platformYAML("local-a", "A", "acme-reader")))
	assert.NotEqual(t, hash(platform), hash(strings.NewReplacer("platform:", "generic:", ", products: []", "").
		Replace(platform)))
	assert.Equal(t, hash(product), hash(strings.Replace(product, "Product local-a", "Renamed", 1)))
}
