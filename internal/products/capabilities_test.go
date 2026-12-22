package products

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewedCapabilities(t *testing.T) {
	ids := SupportedCapabilityIDs()
	require.Contains(t, ids, "http.title")
	ids[0] = "unreviewed"
	assert.NotContains(t, SupportedCapabilityIDs(), "unreviewed")

	title, ok := LookupCapability("http.title")
	require.True(t, ok)
	assert.Equal(t, Capability{ParserRef: "enrichment.extractHTTPTitle", Signal: "http_title"}, title)
	_, ok = LookupCapability("unreviewed")
	assert.False(t, ok)
}

type stubFactProvider struct {
	reads int
}

func (p *stubFactProvider) storedFacts() []StoredFact {
	p.reads++
	return []StoredFact{
		{Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: "Other"},
		{Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: "Example"},
	}
}

func TestPreviewStoredFacts(t *testing.T) {
	provider := new(stubFactProvider)
	signals, err := SignalsFromFacts(provider.storedFacts())
	require.NoError(t, err)
	assert.Equal(t, Signals{"http_title": {"Other", "Example"}}, signals)

	base, err := Load(map[string][]byte{platformPath: []byte(platformYAML)})
	require.NoError(t, err)
	preview, err := base.WithDefinition(productPath, []byte(productYAML))
	require.NoError(t, err)
	assert.Empty(t, base.Evaluate(signals).ProductID)
	assert.Equal(t, "example-product", preview.Evaluate(signals).ProductID)
	assert.Equal(t, 1, provider.reads)
}

func TestRejectUnknownFactReferences(t *testing.T) {
	for _, invalid := range []StoredFact{
		{Source: "unknown", ParserRef: "enrichment.extractHTTPTitle"},
		{Source: "http.title", ParserRef: "unknown"},
		{Source: "http.title"},
	} {
		provider := new(stubFactProvider)
		signals, err := SignalsFromFacts(append(provider.storedFacts(), invalid))
		require.Error(t, err)
		assert.Nil(t, signals)
	}
}

func TestRejectCapabilityChangesInPreview(t *testing.T) {
	base, err := Load(map[string][]byte{platformPath: []byte(platformYAML), productPath: []byte(productYAML)})
	require.NoError(t, err)
	for _, field := range []string{
		"capabilities: [http.title]", "request: {method: GET, path: /example}",
		"parser: enrichment.extractHTTPTitle", "exec: example",
	} {
		for _, proposal := range []string{
			productYAML + field + "\n",
			strings.Replace(productYAML, "strength: strong", "strength: strong, "+field, 1),
		} {
			_, err := base.WithDefinition(productPath, []byte(proposal))
			require.ErrorContains(t, err, strings.Split(field, ":")[0])
		}
	}
}
