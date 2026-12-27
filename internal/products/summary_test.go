package products

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedModelSuggestions(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	rows := catalog.Summary().Products
	index := slices.IndexFunc(rows, func(row SupportedProduct) bool { return row.ID == "devialet" })
	require.NotEqual(t, -1, index)
	row := &rows[index]
	want := []string{"Phantom I 108 dB", "Phantom Ultimate 108 dB", "Phantom I 103 dB", "Phantom II 95 dB",
		"Phantom II 98 dB", "Phantom Ultimate 98 dB", "Phantom Reactor 600", "Phantom Reactor 900", "Phantom Gold",
		"Phantom Silver", "Phantom Classic", "Dione", "Mania", "Phantom 108 dB"}
	require.Equal(t, want, row.Models)
	wire, err := json.Marshal(row)
	require.NoError(t, err)
	require.Contains(t, string(wire), `"models":["Phantom I 108 dB","Phantom Ultimate 108 dB",`)
	row.Models[0] = "changed"
	require.Equal(t, want, catalog.Summary().Products[index].Models)
	match := catalog.MatchSummary(Signals{"hostname": {"devialet"}, "mac_vendor": {"Devialet"}})
	require.Empty(t, match.ProductID)
	require.Empty(t, match.Candidates)
}

func TestSummarySignalsAndCapabilities(t *testing.T) {
	catalog, err := Load(map[string][]byte{"products/example.yaml": []byte(`schema_version: 1
kind: product
id: example
name: Example
manufacturer: Example
provenance: Synthetic
rules:
  - {signal: http_title, operator: exact, pattern: A, strength: strong}
  - {signal: http_title, operator: exact, pattern: B, strength: strong}
`)})
	require.NoError(t, err)
	row := catalog.Summary().Products[0]
	require.Equal(t, []string{"http_title"}, row.Signals)
	require.Equal(t, []string{"http.title"}, row.Capabilities)
	require.Equal(t, []string{}, row.Aliases)
	wire, err := json.Marshal(row)
	require.NoError(t, err)
	require.NotContains(t, string(wire), `"models"`)
}

func platformCandidateCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := Load(map[string][]byte{
		"platforms/stack.yaml": []byte(`schema_version: 1
kind: platform
id: stack
name: Stack
provenance: Synthetic
rules:
  - {signal: os_text, operator: exact, pattern: stack, strength: weak}
`),
		"platforms/other.yaml": []byte(`schema_version: 1
kind: platform
id: other
name: Other
provenance: Synthetic
rules:
  - {signal: os_text, operator: exact, pattern: other, strength: weak}
`),
		"products/alpha.yaml": []byte(`schema_version: 1
kind: product
id: alpha
name: Alpha
manufacturer: Example
platforms: [stack]
provenance: Synthetic
`),
		"products/beta.yaml": []byte(`schema_version: 1
kind: product
id: beta
name: Beta
manufacturer: Example
platforms: [stack, other]
provenance: Synthetic
`),
		"products/gamma.yaml": []byte(`schema_version: 1
kind: product
id: gamma
name: Gamma
manufacturer: Example
platforms: [other]
provenance: Synthetic
`),
		"products/delta.yaml": []byte(`schema_version: 1
kind: product
id: delta
name: Delta
manufacturer: Example
platforms: [stack]
provenance: Synthetic
rules:
  - {signal: http_title, operator: exact, pattern: Delta, strength: moderate}
`),
		"products/solo.yaml": []byte(`schema_version: 1
kind: product
id: solo
name: Solo
manufacturer: Example
platforms: [stack]
provenance: Synthetic
rules:
  - {signal: http_title, operator: exact, pattern: Solo, strength: strong}
`),
	})
	require.NoError(t, err)
	return catalog
}

func TestMatchSummaryPlatformCandidates(t *testing.T) {
	catalog := platformCandidateCatalog(t)

	t.Run("unresolved product lists products on the matched platform", func(t *testing.T) {
		got := catalog.MatchSummary(Signals{"os_text": {"stack"}})
		require.Empty(t, got.ProductID)
		require.Equal(t, []ProductRef{
			{ID: "alpha", Name: "Alpha", Manufacturer: "Example", Platforms: []string{"stack"}},
			{ID: "beta", Name: "Beta", Manufacturer: "Example", Platforms: []string{"stack"}},
			{ID: "delta", Name: "Delta", Manufacturer: "Example", Platforms: []string{"stack"}},
			{ID: "solo", Name: "Solo", Manufacturer: "Example", Platforms: []string{"stack"}},
		}, got.PlatformCandidates)
	})

	t.Run("a product reachable through two matched platforms is listed once", func(t *testing.T) {
		got := catalog.MatchSummary(Signals{"os_text": {"stack", "other"}})
		ids := make([]string, 0, len(got.PlatformCandidates))
		for _, ref := range got.PlatformCandidates {
			ids = append(ids, ref.ID)
		}
		require.Equal(t, []string{"alpha", "beta", "delta", "gamma", "solo"}, ids)
		require.Equal(t, []string{"stack", "other"}, got.PlatformCandidates[1].Platforms)
	})

	t.Run("a product with its own evidence is a candidate, not a platform candidate", func(t *testing.T) {
		got := catalog.MatchSummary(Signals{"os_text": {"stack"}, "http_title": {"Delta"}})
		require.Empty(t, got.ProductID)
		require.Len(t, got.Candidates, 1)
		require.Equal(t, "delta", got.Candidates[0].ID)
		for _, ref := range got.PlatformCandidates {
			require.NotEqual(t, "delta", ref.ID)
		}
	})

	t.Run("a resolved product needs no platform candidates", func(t *testing.T) {
		got := catalog.MatchSummary(Signals{"os_text": {"stack"}, "http_title": {"Solo"}})
		require.Equal(t, "solo", got.ProductID)
		require.NotNil(t, got.PlatformCandidates)
		require.Empty(t, got.PlatformCandidates)
	})

	t.Run("no platform match gives an empty list, not null", func(t *testing.T) {
		got := catalog.MatchSummary(Signals{})
		require.NotNil(t, got.PlatformCandidates)
		require.Empty(t, got.PlatformCandidates)
	})
}

func TestFindProduct(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)

	product, ok := catalog.FindProduct("wiim-pro")
	require.True(t, ok)
	require.Equal(t, ProductRef{ID: "wiim-pro", Name: "WiiM Pro", Manufacturer: "WiiM",
		Platforms: []string{"linkplay"}}, product)

	// Platforms and unknown IDs are not products.
	for _, id := range []string{"linkplay", "no-such-product", ""} {
		_, ok := catalog.FindProduct(id)
		require.False(t, ok, id)
	}
}
