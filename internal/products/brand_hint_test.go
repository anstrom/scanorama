package products

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchBrandNameEmbedded(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)

	for _, test := range []struct {
		name, deviceType, label, want string
	}{
		{"matches case-insensitively", "printer", " hPiA0b1C2.office.example. ", "hp-printers"},
		{"accepts bare label", "printer", "HPI001234", "hp-printers"},
		{"wrong device type", "server", "HPIA0B1C2.local", ""},
		{"no device type", "", "HPIA0B1C2.local", ""},
		{"ignores DNS suffix", "printer", "unit.HPIA0B1C2.local", ""},
		{"requires leftmost label", "printer", ".HPIA0B1C2.local", ""},
		{"requires exact prefix", "printer", "AHPIA0B1C2.local", ""},
		{"requires exact suffix", "printer", "HPIA0B1C2X.local", ""},
		{"requires six digits", "printer", "HPIA0B1C.local", ""},
		{"requires hexadecimal digits", "printer", "HPIZ0B1C2.local", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, catalog.MatchBrandName(test.deviceType, test.label))
		})
	}
	assert.Empty(t, catalog.Evaluate(Signals{hostnameSignal: {"HPIA0B1C2.local"}}).ProductID)
}

func TestMatchBrandNameRequiresOneProduct(t *testing.T) {
	const lamp = "HomeLamp5"
	const kind = "smart_home"
	product := brandHintDefinition("example-lamps", kind, "HomeLamp[0-9]|TableLamp[0-9]") +
		"  - {device_type: smart_home, pattern: 'HomeLamp5'}\n"
	base, err := Load(map[string][]byte{"products/example-lamps.yaml": []byte(product)})
	require.NoError(t, err)
	assert.Equal(t, "example-lamps", base.MatchBrandName(kind, lamp))
	assert.Equal(t, "example-lamps", base.MatchBrandName(kind, "TABLELAMP1"))
	assert.Empty(t, base.MatchBrandName(kind, "xTableLamp1"))
	assert.Empty(t, base.MatchBrandName(kind, "HomeLamp5x"))

	conflicting := brandHintDefinition("other-lamps", kind, lamp)
	other, err := base.WithDefinition("products/other-lamps.yaml", []byte(conflicting))
	require.NoError(t, err)
	assert.Empty(t, other.MatchBrandName(kind, lamp))
	assert.Equal(t, "example-lamps", base.MatchBrandName(kind, lamp))

	definitions := base.Definitions()
	definitions[0].BrandHints[0].Pattern = "Altered"
	assert.Equal(t, "HomeLamp[0-9]|TableLamp[0-9]", base.Definitions()[0].BrandHints[0].Pattern)
}

func TestLoadRejectsInvalidBrandHint(t *testing.T) {
	const id = "example-printers"
	valid := brandHintDefinition(id, "printer", "HPI[0-9a-f]{6}")
	for _, test := range []struct {
		name, path, definition, errorField string
	}{
		{"invalid regex", "products/" + id + ".yaml",
			brandHintDefinition(id, "printer", "["), "brand_hints[0].pattern"},
		{"cannot escape anchors", "products/" + id + ".yaml",
			brandHintDefinition(id, "printer", "foo)|bar(?:"), "brand_hints[0].pattern"},
		{"unsupported type", "products/" + id + ".yaml",
			brandHintDefinition(id, "wrong_type", "HPI"), "brand_hints[0].device_type"},
		{"unknown type", "products/" + id + ".yaml",
			brandHintDefinition(id, "unknown", "HPI"), "brand_hints[0].device_type"},
		{"platform", "platforms/" + id + ".yaml",
			strings.Replace(valid, "kind: product", "kind: platform", 1), "validate schema"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Load(map[string][]byte{test.path: []byte(test.definition)})
			require.ErrorContains(t, err, test.errorField)
		})
	}
}

func TestStoreReloadBrandHints(t *testing.T) {
	const id = "example-printers"
	const deviceType = "printer"
	const label = "ExamplePrinter12.local"
	adminDir := t.TempDir()
	store := openTestStore(t, t.TempDir(), adminDir)
	baseline := store.Snapshot().Catalog
	assert.Empty(t, baseline.MatchBrandName(deviceType, label))

	writePattern := func(pattern string) {
		t.Helper()
		definition := brandHintDefinition(id, deviceType, pattern)
		data, err := json.Marshal(adminCatalog{Rules: []LocalRule{{ID: id, YAML: definition}}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(adminDir, stateName), data, 0o600))
	}

	writePattern("ExamplePrinter[0-9]{2}")
	require.NoError(t, store.Reload())
	active := store.Snapshot().Catalog
	assert.Equal(t, id, active.MatchBrandName(deviceType, label))
	assert.Empty(t, baseline.MatchBrandName(deviceType, label))

	writePattern("[")
	require.ErrorContains(t, store.Reload(), "administrator catalog rejected")
	assert.Same(t, active, store.Snapshot().Catalog)

	writePattern("DifferentPrinter[0-9]{2}")
	require.NoError(t, store.Reload())
	assert.Empty(t, store.Snapshot().Catalog.MatchBrandName(deviceType, label))
	assert.Equal(t, id, active.MatchBrandName(deviceType, label))
}

func brandHintDefinition(id, deviceType, pattern string) string {
	return fmt.Sprintf(`schema_version: 1
kind: product
id: %s
name: Example family
manufacturer: Example
provenance: Synthetic test family.
brand_hints:
  - {device_type: %s, pattern: '%s'}
`, id, deviceType, pattern)
}
