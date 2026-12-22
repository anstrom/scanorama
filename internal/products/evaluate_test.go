package products

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/devicetype"
)

//go:embed testdata/catalog-fixtures.yaml
var fixtureData []byte

type catalogFixture struct {
	TypeSignals devicetype.Signals `yaml:"type_signals"`
	Name        string             `yaml:"name"`
	Signals     Signals            `yaml:"signals"`
	Product     string             `yaml:"product"`
	Platforms   []string           `yaml:"platforms"`
	Type        devicetype.Type    `yaml:"type"`
}

func catalogFixtures(t *testing.T) []catalogFixture {
	t.Helper()
	var fixtures []catalogFixture
	decoder := yaml.NewDecoder(strings.NewReader(string(fixtureData)))
	decoder.KnownFields(true)
	require.NoError(t, decoder.Decode(&fixtures))
	require.NotEmpty(t, fixtures)
	return fixtures
}

func fixtureCollisions(catalog *Catalog, fixtures []catalogFixture) []string {
	var collisions []string
	for i := range fixtures {
		fixture := &fixtures[i]
		result := catalog.Evaluate(fixture.Signals)
		if result.ProductID != fixture.Product || result.Ambiguous {
			collisions = append(collisions, fmt.Sprintf("%s: expected product %q, got %q (ambiguous=%t, candidates=%v)",
				fixture.Name, fixture.Product, result.ProductID, result.Ambiguous, matchIDs(result.ProductCandidates)))
		}
		if !slices.Equal(matchIDs(result.PlatformMatches), fixture.Platforms) {
			collisions = append(collisions, fmt.Sprintf("%s: expected platforms %v, got %v",
				fixture.Name, fixture.Platforms, matchIDs(result.PlatformMatches)))
		}
	}
	return collisions
}

func matchIDs(matches []Match) []string {
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		ids = append(ids, match.ID)
	}
	return ids
}

func TestFullCatalogFixtures(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	fixtures := catalogFixtures(t)
	assert.Empty(t, fixtureCollisions(catalog, fixtures))
	for i := range fixtures {
		fixture := &fixtures[i]
		t.Run(fixture.Name, func(t *testing.T) {
			assert.Equal(t, fixture.Type, devicetype.Classify(fixture.TypeSignals).Type)
		})
	}
}

const proposalPath = "products/synthetic-product.yaml"

func productProposal(rules string) []byte {
	return []byte(`schema_version: 1
kind: product
id: synthetic-product
name: Synthetic Product
manufacturer: Synthetic
provenance: Synthetic test definition.
rules:
` + rules)
}

func TestProposalAdditionAndFixtureCollisions(t *testing.T) {
	baseline, err := LoadEmbedded()
	require.NoError(t, err)
	hash := baseline.RulesHash()
	fixtures := catalogFixtures(t)
	proposal, err := baseline.WithDefinition(proposalPath, productProposal(
		"  - {signal: os_text, operator: regex, pattern: '.+', strength: strong}\n"))
	require.NoError(t, err)

	collisions := strings.Join(fixtureCollisions(proposal, fixtures), "\n")
	for _, suffix := range []string{"positive", "near-miss", "insufficient-evidence"} {
		assert.Contains(t, collisions, "synology-dsm-"+suffix+":")
	}
	assert.True(t, proposal.Evaluate(Signals{"os_text": {"Synology DiskStation DSM 7"}}).Ambiguous)
	assert.NotEqual(t, hash, proposal.RulesHash())
	assert.Equal(t, hash, baseline.RulesHash())
	assert.Empty(t, fixtureCollisions(baseline, fixtures))
}

func TestProposalReplacement(t *testing.T) {
	baseline, err := LoadEmbedded()
	require.NoError(t, err)
	const path = "products/synology-dsm.yaml"
	original, err := embedded.ReadFile(path)
	require.NoError(t, err)
	changed := strings.ReplaceAll(string(original), "Synology DiskStation", "Synthetic DiskStation")
	candidate, err := baseline.WithDefinition(path, []byte(changed))
	require.NoError(t, err)
	assert.NotEqual(t, baseline.RulesHash(), candidate.RulesHash())
	assert.Equal(t, len(baseline.Definitions()), len(candidate.Definitions()))
	signals := Signals{"os_text": {"Synology DiskStation"}}
	assert.Equal(t, "synology-dsm", baseline.Evaluate(signals).ProductID)
	assert.Empty(t, candidate.Evaluate(signals).ProductID)
	assert.Equal(t, "synology-dsm", candidate.Evaluate(Signals{"os_text": {"Synthetic DiskStation"}}).ProductID)

	invalid := strings.Replace(changed, "rules:", "platforms: [missing-platform]\nrules:", 1)
	_, err = baseline.WithDefinition(path, []byte(invalid))
	require.ErrorContains(t, err, "reference an existing platform")
	assert.Equal(t, "synology-dsm", baseline.Evaluate(signals).ProductID)
}

func TestEvaluateEvidence(t *testing.T) {
	baseline, err := LoadEmbedded()
	require.NoError(t, err)
	rules := `  - {signal: http_title, operator: prefix, pattern: Example, strength: weak}
  - {signal: http_title, operator: exact, pattern: Example Device, strength: moderate}
  - {signal: service_banner, operator: prefix, pattern: SSH-, strength: strong}
  - {signal: http_body, operator: exact, pattern: Nothing matches the given URI, strength: strong}
  - {signal: mac_vendor, operator: exact, pattern: Example, strength: strong}
`
	proposal, err := baseline.WithDefinition(proposalPath, productProposal(rules))
	require.NoError(t, err)
	evaluation := proposal.Evaluate(Signals{
		"http_title":     {"Example Device", " Example Device ", "Example Service", " "},
		"service_banner": {"SSH-2.0 Example"},
		"http_body":      {"Nothing matches the given URI", "Nothing matches the given URI"},
		"mac_vendor":     {"Example"},
	})
	assert.Empty(t, evaluation.ProductID)
	assert.False(t, evaluation.Ambiguous)
	require.Len(t, evaluation.PlatformMatches, 1)
	assert.Equal(t, "esp-idf", evaluation.PlatformMatches[0].ID)
	assert.Len(t, evaluation.PlatformMatches[0].Evidence, 1)
	require.Len(t, evaluation.ProductCandidates, 1)
	evidence := evaluation.ProductCandidates[0].Evidence
	require.Len(t, evidence, 5)
	assert.True(t, evidence[0].Shared)
	assert.Equal(t, StrengthModerate, evidence[1].Rule.Strength)
	assert.Equal(t, "Example Device", evidence[1].Value)
	assert.Equal(t, StrengthWeak, evidence[2].Rule.Strength)
	assert.True(t, evidence[4].Shared)
}

func TestEvaluateLeavesQualifyingSiblingsUnresolved(t *testing.T) {
	baseline, err := LoadEmbedded()
	require.NoError(t, err)
	proposal, err := baseline.WithDefinition(proposalPath, productProposal(
		"  - {signal: os_text, operator: contains, pattern: DiskStation, strength: strong}\n"))
	require.NoError(t, err)
	const name = "Synology DiskStation"
	input := devicetype.Signals{OSName: name, OSManual: true}
	before := devicetype.Classify(input)
	result := proposal.Evaluate(Signals{"os_text": {name}})
	assert.True(t, result.Ambiguous)
	assert.Empty(t, result.ProductID)
	assert.Equal(t, []string{"synology-dsm", "synthetic-product"}, matchIDs(result.ProductCandidates))

	// Both products qualify and two keywords hit the same trusted text row.
	// That row still contributes exactly once to the type decision.
	assert.Equal(t, map[devicetype.Type]int{devicetype.NAS: 55}, before.Scores)
	assert.Equal(t, before, devicetype.Classify(input))
}
