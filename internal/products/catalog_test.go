package products

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	productPath = "products/example-product.yaml"
	productYAML = `schema_version: 1
kind: product
id: example-product
name: Example Product
manufacturer: Example
aliases: [Example Alias]
models: [Model A, Model B]
provenance: Synthetic fixture.
documentation: [https://example.com/product]
platforms: [example-platform]
rules:
  - {signal: http_title, operator: exact, pattern: Example, strength: strong}
  - {signal: hostname, operator: regex, pattern: '^example-[0-9]+$', strength: weak}
`
	platformPath = "platforms/example-platform.yaml"
	platformYAML = `schema_version: 1
kind: platform
id: example-platform
name: Example Platform
provenance: Synthetic fixture.
rules:
  - {signal: service_banner, operator: prefix, pattern: Example, strength: moderate}
`
)

func TestLoadEmbedded(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	byID := make(map[string]Definition)
	for _, definition := range catalog.Definitions() {
		byID[definition.ID] = definition
	}
	assert.Equal(t, KindGeneric, byID["network-services"].Kind)
	assert.Equal(t, KindPlatform, byID["esp-idf"].Kind)
	assert.NotEmpty(t, byID["esp-idf"].Rules)
	assert.Equal(t, KindProduct, byID["synology-dsm"].Kind)
	assert.NotEmpty(t, byID["synology-dsm"].Rules)
	assert.Equal(t, KindProduct, byID["mill-heaters"].Kind)
	assert.Regexp(t, "^[a-f0-9]{64}$", catalog.RulesHash())
}

func TestValidateDefinition(t *testing.T) {
	definition, err := ValidateDefinition(productPath, []byte(productYAML))
	require.NoError(t, err)
	assert.Equal(t, SchemaVersion, definition.SchemaVersion)
	assert.Equal(t, []string{"example-platform"}, definition.Platforms)
	assert.Equal(t, []string{"Model A", "Model B"}, definition.Models)
	assert.Equal(t, StrengthStrong, definition.Rules[0].Strength)
}

func TestValidateDefinitionModels(t *testing.T) {
	for _, tc := range []struct {
		name, path, yaml string
	}{
		{"empty", productPath, strings.Replace(productYAML, "[Model A, Model B]", `[""]`, 1)},
		{"duplicate", productPath, strings.Replace(productYAML, "[Model A, Model B]", "[Model A, Model A]", 1)},
		{"untrimmed", productPath, strings.Replace(productYAML, "[Model A, Model B]", `["\u202fModel A"]`, 1)},
		{"control", productPath, strings.Replace(productYAML, "[Model A, Model B]", `["Model\u0085A"]`, 1)},
		{"over limit", productPath, strings.Replace(productYAML, "Model A", strings.Repeat("ø", 121), 1)},
		{"platform", platformPath, platformYAML + "models: [Model A]\n"},
		{"generic pack", "generic/example-platform.yaml",
			strings.Replace(platformYAML, "kind: platform", "kind: generic", 1) + "models: [Model A]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateDefinition(tc.path, []byte(tc.yaml))
			require.Error(t, err)
			if tc.path == productPath {
				require.ErrorContains(t, err, "models")
			}
		})
	}
}

func TestValidateDefinitionRejectsInvalidDocuments(t *testing.T) {
	tests := []struct {
		name string
		path string
		yaml string
		want string
	}{
		{"unknown field", productPath, productYAML + "unknown: value\n", "unknown"},
		{"numeric weight", productPath, strings.Replace(productYAML, "strength: strong", "weight: 40", 1), "weight"},
		{"reviewed field", productPath, productYAML + "probe: /status\n", "probe"},
		{"missing provenance", productPath, strings.Replace(productYAML, "provenance: Synthetic fixture.\n", "", 1),
			"provenance"},
		{"missing manufacturer", productPath, strings.Replace(productYAML, "manufacturer: Example\n", "", 1),
			"manufacturer"},
		{"invalid ID", productPath, strings.Replace(productYAML, "id: example-product", "id: Example_Product", 1),
			"id"},
		{"malformed regex", productPath, strings.Replace(productYAML, "^example-[0-9]+$", "[", 1), "rules[1].pattern"},
		{"unsupported strength", productPath, strings.Replace(productYAML, "strong", "extreme", 1), "strength"},
		{"unsupported signal", productPath, strings.Replace(productYAML, "http_title", "raw_packet", 1), "signal"},
		{"blank pattern", productPath, strings.Replace(productYAML, "pattern: Example", "pattern: ' '", 1), "pattern"},
		{"duplicate rule", platformPath, platformYAML + platformYAML[strings.LastIndex(platformYAML, "  -"):],
			"rules"},
		{"incompatible version", productPath, strings.Replace(productYAML, "version: 1", "version: 2", 1),
			"schema_version 2 is unsupported, expected 1"},
		{"missing version", productPath, strings.TrimPrefix(productYAML, "schema_version: 1\n"), "schema_version"},
		{"URL credentials", productPath, strings.Replace(productYAML, "https://example", "https://user@example", 1),
			"documentation[0]"},
		{"mismatched path", "./" + productPath, productYAML, "expected canonical path " + `"` + productPath + `"`},
		{"multiple documents", productPath, productYAML + "---\n" + productYAML, "one YAML document"},
		{"duplicate YAML key", productPath, productYAML + "name: Duplicate\n", "already defined"},
		{"malformed YAML", productPath, "rules: [\n", "decode YAML"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ValidateDefinition(test.path, []byte(test.yaml))
			require.ErrorContains(t, err, test.path)
			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestLoadRejectsCatalogConflicts(t *testing.T) {
	t.Run("missing reference", func(t *testing.T) {
		_, err := Load(map[string][]byte{productPath: []byte(productYAML)})
		require.ErrorContains(t, err, productPath+`: platforms[0]: "example-platform"`)
	})
	t.Run("wrong reference kind", func(t *testing.T) {
		product := strings.Replace(productYAML, "[example-platform]", "[example-product]", 1)
		_, err := Load(map[string][]byte{productPath: []byte(product)})
		require.ErrorContains(t, err, `"example-product" must reference an existing platform`)
	})
	t.Run("duplicate ID", func(t *testing.T) {
		platform := strings.Replace(platformYAML, "id: example-platform", "id: example-product", 1)
		path := "platforms/example-product.yaml"
		_, err := Load(map[string][]byte{productPath: []byte(productYAML), path: []byte(platform)})
		require.ErrorContains(t, err, productPath+`: duplicate ID "example-product" already defined in `+path)
	})
}

func TestRulesHash(t *testing.T) {
	load := func(product string, platformFirst bool) *Catalog {
		t.Helper()
		files := make(map[string][]byte)
		if platformFirst {
			files[platformPath] = []byte(platformYAML)
			files[productPath] = []byte(product)
		} else {
			files[productPath] = []byte(product)
			files[platformPath] = []byte(platformYAML)
		}
		catalog, err := Load(files)
		require.NoError(t, err)
		return catalog
	}
	baseline := load(productYAML, false)
	reordered := strings.Split(productYAML, "\n  - ")
	require.Len(t, reordered, 3)
	reorderedYAML := strings.Join([]string{reordered[0], strings.TrimSpace(reordered[2]), reordered[1]}, "\n  - ")
	assert.Equal(t, baseline.RulesHash(), load(reorderedYAML, true).RulesHash())
	metadata := strings.Replace(productYAML, "Example Alias", "Another Alias", 1)
	metadata = strings.Replace(metadata, "Model A", "Another Model", 1)
	assert.Equal(t, baseline.RulesHash(), load("# comment\n"+metadata, true).RulesHash())
	for _, change := range [][2]string{
		{"pattern: Example", "pattern: Another"},
		{"strength: strong", "strength: moderate"},
		{"signal: http_title", "signal: os_text"},
		{"operator: exact", "operator: prefix"},
	} {
		modified := strings.Replace(productYAML, change[0], change[1], 1)
		assert.NotEqual(t, baseline.RulesHash(), load(modified, false).RulesHash(), change[1])
	}
}

func TestCatalogDefinitionsAreIndependent(t *testing.T) {
	catalog, err := Load(map[string][]byte{
		productPath: []byte(productYAML), platformPath: []byte(platformYAML),
	})
	require.NoError(t, err)
	original := catalog.Definitions()
	require.Len(t, original, 2)
	assert.Equal(t, KindPlatform, original[0].Kind)
	assert.Equal(t, KindProduct, original[1].Kind)

	copyOfDefinitions := catalog.Definitions()
	copyOfDefinitions[1].ID = "changed"
	copyOfDefinitions[1].Aliases[0] = "changed"
	copyOfDefinitions[1].Models[0] = "changed"
	copyOfDefinitions[1].Documentation[0] = "changed"
	copyOfDefinitions[1].Platforms[0] = "changed"
	copyOfDefinitions[1].Rules[0].Pattern = "changed"
	assert.Equal(t, original, catalog.Definitions())
}
