package productrules_test

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/productrules"
	"github.com/anstrom/scanorama/internal/products"
)

type references struct {
	Keywords, Ports, MDNS, OIDs []string
	Hostnames, Models           []string
}

func TestInventoryCoverage(t *testing.T) {
	file, err := os.Open("inventory.yaml")
	require.NoError(t, err)
	defer file.Close()
	var inventory map[string]references
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	require.NoError(t, decoder.Decode(&inventory))
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	defs := make(map[string]products.Definition)
	for _, d := range catalog.Definitions() {
		defs[d.ID] = d
		if d.Provenance == "Scanorama device type inventory (#1532)." {
			assert.Contains(t, inventory, d.ID)
			assert.Empty(t, d.Rules, d.ID)
			assert.Contains(t, d.Notes, "Type hint only", d.ID)
		}
	}
	var covered references
	for id, r := range inventory {
		if id != "generic" {
			require.Contains(t, defs, id)
			assert.NotEqual(t, products.KindGeneric, defs[id].Kind, id)
		}
		assert.NotEqual(t, references{}, r, id)
		covered.Keywords = append(covered.Keywords, r.Keywords...)
		covered.Ports = append(covered.Ports, r.Ports...)
		covered.MDNS = append(covered.MDNS, r.MDNS...)
		covered.OIDs = append(covered.OIDs, r.OIDs...)
		covered.Hostnames = append(covered.Hostnames, r.Hostnames...)
		covered.Models = append(covered.Models, r.Models...)
	}
	checkLookups(t, covered)
}

func unique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

func checkLookups(t *testing.T, covered references) {
	t.Helper()
	c := productrules.Builtin()
	var keywords []string
	oids := make([]string, 0, len(c.OID))
	for _, row := range slices.Concat(c.Vendor, c.Text, c.Title) {
		keywords = append(keywords, row.Keywords...)
	}
	for _, row := range c.OID {
		oids = append(oids, row.Prefix)
	}
	assert.ElementsMatch(t, unique(keywords), unique(covered.Keywords))
	assert.ElementsMatch(t, oids, unique(covered.OIDs))
	assert.ElementsMatch(t, slices.Collect(maps.Keys(c.Port)), unique(covered.Ports))
	assert.ElementsMatch(t, slices.Collect(maps.Keys(c.MDNS)), unique(covered.MDNS))
	checkPatterns(t, c.Hostname, covered.Hostnames)
	checkPatterns(t, c.MDNSModel, covered.Models)
	// The exact-model table is exclusively the Apple Mac form-factor exception.
	for model := range c.MacModels {
		assert.Regexp(t, `^mac[0-9]+,[0-9]+$`, model)
	}
}

func checkPatterns(t *testing.T, rules []productrules.PatternRule, examples []string) {
	t.Helper()
	matched := make(map[string]bool)
	for _, r := range rules {
		re := regexp.MustCompile("(?i)" + r.Pattern)
		found := false
		for _, example := range examples {
			if re.MatchString(example) {
				matched[example] = true
				found = true
			}
		}
		assert.True(t, found, "unmapped pattern %s", r.Pattern)
	}
	for _, example := range examples {
		assert.True(t, matched[example], "unmatched inventory example %s", example)
	}
}
