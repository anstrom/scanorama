package products

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func confirmedContribution(manufacturer, product string, observed Signals) ContributionInput {
	return ContributionInput{
		Manufacturer: manufacturer, Product: product, ConfirmedPublicIdentity: true, Observed: observed,
	}
}

func isolatedContributionSource() contributionSource {
	return contributionSource{
		definitions: fstest.MapFS{
			"products/synology-dsm.yaml": {Data: []byte(`schema_version: 1
kind: product
id: synology-dsm
name: DiskStation Manager
manufacturer: Synology
aliases: [DSM]
provenance: Synthetic test.
rules:
  - {signal: os_text, operator: contains, pattern: Synology DiskStation, strength: strong}
`)},
			"products/mill-heaters.yaml": {Data: []byte(`schema_version: 1
kind: product
id: mill-heaters
name: Mill heaters
manufacturer: Mill
provenance: Synthetic test.
notes: Synthetic note.
`)},
		},
		fixtures: fstest.MapFS{
			"testdata/catalog-fixtures.yaml": {Data: []byte(`- name: synthetic-existing
  signals: {os_text: [Synology DiskStation]}
  product: synology-dsm
  type: unknown
`)},
		},
	}
}

func TestContributionNewDraftAppliesOffline(t *testing.T) {
	const title = "Northstar WaveBox"
	input := confirmedContribution("Northstar", "WaveBox", Signals{
		publicTitleSignal: {title, "Home Network unique-private-title"},
		"hostname":        {"private-kitchen-unique-host.home"},
		"snmp_text":       {"Serial UNIQUE-SN-854821 firmware 12.44.987"},
		"http_body":       {"<script>leak unique-private-value</script>"},
		"mac_vendor":      {"aa:bb:cc:44:55:66"},
		"port":            {"192.168.141.113"},
		"private_record":  {"local-private-rule-value"},
	})
	source := isolatedContributionSource()
	draft, err := source.draft(input)
	require.NoError(t, err)
	require.Equal(t, ContributionNew, draft.Decision)
	require.NotNil(t, draft.Patch)
	require.Len(t, draft.Patch.Files, 2)
	assert.Equal(t, "northstar-wavebox", draft.ProductID)
	assert.Equal(t, 1, draft.Patch.Version)
	assert.Equal(t, SchemaVersion, draft.Patch.SchemaVersion)
	assert.Contains(t, draft.Patch.PRTitle, title)
	assert.Contains(t, draft.Patch.Provenance, "confirmed firsthand")
	for signal, values := range input.Observed {
		for _, value := range values {
			if signal != publicTitleSignal || value != title {
				assertDraftOmits(t, draft, value)
			}
		}
	}
	for _, marker := range []string{"unique-private", "UNIQUE-SN", "aa:bb:", "192.168.", "12.44.987", "<script>"} {
		assertDraftOmits(t, draft, marker)
	}
	assertAppliedContribution(t, source, draft, title)
}

func assertDraftOmits(t *testing.T, draft ContributionDraft, value string) {
	t.Helper()
	var serialized bytes.Buffer
	encoder := json.NewEncoder(&serialized)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(draft))
	assert.NotContains(t, serialized.String(), value)
}

func assertAppliedContribution(t *testing.T, source contributionSource, draft ContributionDraft, title string) {
	t.Helper()
	baseline, err := loadCatalogFiles(source.definitions)
	require.NoError(t, err)
	require.NotNil(t, draft.Patch)
	assert.Equal(t, baseline.RulesHash(), draft.Patch.BaseRulesHash)
	path, ok := strings.CutPrefix(draft.Patch.Files[0].Path, contributionRoot)
	require.True(t, ok)
	applied, err := baseline.WithDefinition(path, []byte(draft.Patch.Files[0].Content))
	require.NoError(t, err)
	assert.Equal(t, draft.Patch.CandidateRulesHash, applied.RulesHash())
	assert.Equal(t, applied.RulesHash(), draft.Candidate().RulesHash())
	assert.Equal(t, draft.ProductID, applied.Evaluate(Signals{publicTitleSignal: {title}}).ProductID)
	assert.Empty(t, baseline.Evaluate(Signals{publicTitleSignal: {title}}).ProductID)

	fixturePath, ok := strings.CutPrefix(draft.Patch.Files[1].Path, contributionRoot)
	require.True(t, ok)
	baseData, err := fs.ReadFile(source.fixtures, "testdata/catalog-fixtures.yaml")
	require.NoError(t, err)
	files := fstest.MapFS{
		"testdata/catalog-fixtures.yaml": {Data: baseData},
		fixturePath:                      {Data: []byte(draft.Patch.Files[1].Content)},
	}
	fixtures, err := readCatalogFixtureFiles(files)
	require.NoError(t, err)
	builtIn, err := decodeCatalogFixtures(baseData)
	require.NoError(t, err)
	assert.Len(t, fixtures, len(builtIn)+3)
	assert.Empty(t, fixtureCollisions(applied, fixtures))
	assert.NotEmpty(t, fixtureCollisions(baseline, fixtures))
}

func TestContributionExistingRecognitionAndAmendments(t *testing.T) {
	covered, err := DraftContribution(confirmedContribution("Synology", "DSM", Signals{
		"os_text": {"Synology DiskStation DSM 7 unique-private-example"},
	}))
	require.NoError(t, err)
	assert.Equal(t, ContributionAlreadyCovered, covered.Decision)
	assert.Equal(t, "synology-dsm", covered.ProductID)
	assert.Nil(t, covered.Patch)
	assertDraftOmits(t, covered, "unique-private-example")

	source := isolatedContributionSource()
	for _, test := range []struct {
		manufacturer, product, title, id, oldRule string
	}{
		{"Synology", "DSM", "Synology DSM", "synology-dsm", "Synology DiskStation"},
		{"Mill", "Mill heaters", "Mill heaters", "mill-heaters", ""},
	} {
		t.Run(test.id, func(t *testing.T) {
			draft, err := source.draft(confirmedContribution(test.manufacturer, test.product, Signals{
				publicTitleSignal: {test.title},
			}))
			require.NoError(t, err)
			require.Equal(t, ContributionAmend, draft.Decision)
			assert.Equal(t, test.id, draft.ProductID)
			assertAppliedContribution(t, source, draft, test.title)
			baseline, err := loadCatalogFiles(source.definitions)
			require.NoError(t, err)
			for i := range baseline.definitions {
				original := &baseline.definitions[i]
				if original.ID == draft.ProductID {
					amended, err := ValidateDefinition(original.canonicalPath(), []byte(draft.Patch.Files[0].Content))
					require.NoError(t, err)
					assert.Equal(t, original.Provenance, amended.Provenance)
					assert.Equal(t, original.Name, amended.Name)
					assert.Equal(t, original.Aliases, amended.Aliases)
					assert.Equal(t, original.Notes, amended.Notes)
					require.Len(t, amended.Rules, len(original.Rules)+1)
					assert.True(t, slices.Equal(original.Rules, amended.Rules[:len(original.Rules)]))
				}
			}
			if test.oldRule != "" {
				assert.Equal(t, test.id, draft.Candidate().Evaluate(Signals{"os_text": {test.oldRule}}).ProductID)
			}
		})
	}
}

func confirmedContributionTitle(manufacturer, product string) ContributionInput {
	return confirmedContribution(manufacturer, product, Signals{
		publicTitleSignal: {publicProductTitle(manufacturer, product)},
	})
}

func TestContributionKeepsUnsafeOrInsufficientEvidenceLocal(t *testing.T) {
	tests := []struct {
		name  string
		input ContributionInput
		omit  string
	}{
		{"unconfirmed", ContributionInput{Manufacturer: "Acme", Product: "InternalLab", Observed: Signals{
			publicTitleSignal: {"Acme InternalLab"},
		}}, "InternalLab"},
		{"multiline manufacturer", confirmedContributionTitle("Acme\nunique-inject: value", "WaveBox"),
			"unique-inject"},
		{"path product", confirmedContributionTitle("Acme", "../unique-buffer"), "unique-buffer"},
		{"raw IP", confirmedContributionTitle("Acme", "Rack 192.168.141.113"), "192.168."},
		{"MAC token", confirmedContributionTitle("Acme", "ab-cd-ef-11-22-33"), "ab-cd-ef-11-22-33"},
		{"compact MAC in product", confirmedContributionTitle("Acme", "Studio AABBCCDDEEFF"), "AABBCCDDEEFF"},
		{"compact MAC in vendor", confirmedContributionTitle("Studio aaBbCcDdEeFf", "WaveBox"), "aaBbCcDdEeFf"},
		{"grouped MAC in product", confirmedContributionTitle("Acme", "Studio AABB-CCDD-EEFF"), "AABB-CCDD-EEFF"},
		{"grouped MAC in vendor", confirmedContributionTitle("Studio aabb ccdd eeff", "WaveBox"), "aabb ccdd eeff"},
		{"colon MAC", confirmedContributionTitle("Acme", "aa:bb:cc:dd:ee:ff"), "aa:bb:cc:dd:ee:ff"},
		{"dotted MAC", confirmedContributionTitle("AABB.CCDD.EEFF", "WaveBox"), "AABB.CCDD.EEFF"},
		{"serial identifier", confirmedContributionTitle("Acme", "WaveBox SN44219922"), "44219922"},
		{"firmware token", confirmedContributionTitle("Acme", "WaveBox FW921"), "FW921"},
		{"private label", confirmedContributionTitle("Acme", "PrivateKiosk private"), "PrivateKiosk"},
		{"generic-only", confirmedContribution("Acme", "Acme Dashboard", Signals{
			publicTitleSignal: {"Acme Dashboard"},
			"http_body":       {"Nothing matches the given URI"},
		}), "Acme Dashboard"},
		{"shared platform", confirmedContribution("Acme", "WaveBox", Signals{
			"http_body": {"Nothing matches the given URI"},
		}), "Nothing matches the given URI"},
		{"site-only title", confirmedContribution("Acme", "WaveBox", Signals{
			publicTitleSignal: {"Acme WaveBox private-room-secret"},
			"hostname":        {"acme-wavebox-room"},
		}), "private-room-secret"},
		{"manual type only", confirmedContribution("Acme", "WaveBox", Signals{
			"manual_device_type": {"nas"},
		}), "WaveBox"},
		{"conflicting existing product", confirmedContribution("Acme", "WaveBox", Signals{
			publicTitleSignal: {"Acme WaveBox"},
			"os_text":         {"Synology DiskStation admin-host-unique"},
		}), "admin-host-unique"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			draft, err := DraftContribution(test.input)
			require.NoError(t, err)
			assert.Equal(t, ContributionKeepLocal, draft.Decision)
			assert.NotEmpty(t, draft.Reason)
			assert.NotEmpty(t, draft.MissingEvidence)
			assert.Nil(t, draft.Patch)
			assert.Nil(t, draft.Candidate())
			assertDraftOmits(t, draft, test.omit)
		})
	}
}

func TestContributionCandidateRejectsCompetingProduct(t *testing.T) {
	source := isolatedContributionSource()
	baseline, err := loadCatalogFiles(source.definitions)
	require.NoError(t, err)
	baseline, err = baseline.WithDefinition(proposalPath, productProposal(
		"  - {signal: http_title, operator: exact, pattern: Northstar WaveBox, strength: strong}\n"))
	require.NoError(t, err)

	definition := &Definition{
		SchemaVersion: SchemaVersion, Kind: KindProduct, ID: "northstar-wavebox",
		Name: "WaveBox", Manufacturer: "Northstar", Provenance: contributionProvenance,
	}
	rule := Rule{
		Signal: publicTitleSignal, Operator: OperatorExact, Pattern: "Northstar WaveBox", Strength: StrengthStrong,
	}
	draft, err := source.buildContribution(baseline, definition, rule,
		Signals{publicTitleSignal: {"Northstar WaveBox"}}, ContributionNew)
	require.NoError(t, err)
	assert.Equal(t, ContributionKeepLocal, draft.Decision)
	assert.Nil(t, draft.Patch)
	assertDraftOmits(t, draft, "Northstar WaveBox")
}

func TestContributionCaseAlternativesKeepBothFixtures(t *testing.T) {
	source := isolatedContributionSource()
	apply := func(draft ContributionDraft) {
		t.Helper()
		require.Equal(t, ContributionAmend, draft.Decision)
		definition, fixture := draft.Patch.Files[0], draft.Patch.Files[1]
		definitionPath := strings.TrimPrefix(definition.Path, contributionRoot)
		fixturePath := strings.TrimPrefix(fixture.Path, contributionRoot)
		definitions := source.definitions.(fstest.MapFS)
		fixtures := source.fixtures.(fstest.MapFS)
		require.NotContains(t, fixtures, fixturePath, "a contributed fixture must never be overwritten")
		definitions[definitionPath] = &fstest.MapFile{Data: []byte(definition.Content)}
		fixtures[fixturePath] = &fstest.MapFile{Data: []byte(fixture.Content)}
	}

	first, err := source.draft(confirmedContributionTitle("Synology", "DSM"))
	require.NoError(t, err)
	apply(first)
	second, err := source.draft(confirmedContributionTitle("Synology", "Dsm"))
	require.NoError(t, err)
	apply(second)
	catalog, err := loadCatalogFiles(source.definitions)
	require.NoError(t, err)
	fixtures, err := readCatalogFixtureFiles(source.fixtures)
	require.NoError(t, err)
	assert.Len(t, fixtures, 7)
	assert.Empty(t, fixtureCollisions(catalog, fixtures))
}

func TestInventoryHintAmendment(t *testing.T) {
	source := isolatedContributionSource()
	const path = "products/example-speaker.yaml"
	source.definitions.(fstest.MapFS)[path] = &fstest.MapFile{Data: []byte(`schema_version: 1
kind: product
id: example-speaker
manufacturer: Example
name: Speaker
provenance: Scanorama device type inventory (#1532).
notes: Type hint only. This entry does not identify a product or model.
`)}
	draft, err := source.draft(confirmedContributionTitle("Example", "Speaker"))
	require.NoError(t, err)
	require.Equal(t, ContributionAmend, draft.Decision)
	assertAppliedContribution(t, source, draft, "Example Speaker")
	definition, err := ValidateDefinition(path, []byte(draft.Patch.Files[0].Content))
	require.NoError(t, err)
	assert.Contains(t, definition.Provenance, "#1532")
	assert.Contains(t, definition.Provenance, contributionProvenance)
	assert.NotContains(t, definition.Notes, "Type hint only")
	source.definitions.(fstest.MapFS)["products/example.yaml"] = &fstest.MapFile{Data: []byte(`schema_version: 1
kind: product
id: example
manufacturer: Example
name: Example
provenance: Synthetic vendor.
`)}
	refused, err := source.draft(confirmedContributionTitle("Example", "Example"))
	require.NoError(t, err)
	require.Equal(t, ContributionKeepLocal, refused.Decision)
	require.Nil(t, refused.Patch)
}
