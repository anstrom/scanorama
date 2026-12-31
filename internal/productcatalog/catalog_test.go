package productcatalog

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestCatalogExamples(t *testing.T) {
	products, err := Load(os.DirFS("../../docs/examples/product-catalog"))
	require.NoError(t, err)
	byID := make(map[string]Product)
	for i := range products {
		p := &products[i]
		byID[p.ID] = *p
		data, err := yaml.Marshal(p)
		require.NoError(t, err)
		decoded, err := Decode(data)
		require.NoError(t, err)
		require.Equal(t, *p, decoded)
	}
	require.Equal(t, Hardware, byID["ubiquiti-edgerouter-x"].Kind)
	require.Equal(t, OS, byID["synology-dsm"].Kind)
	require.Equal(t, Software, byID["gitlab"].Kind)
	require.Equal(t, "northstar-wave", byID["northstar-wave-mini"].Relations.Parent)
}

const example = `kind: hardware
id: speaker
vendor: Northstar
name: Speaker
source: {provider: example}
`

func TestSchemaBoundaries(t *testing.T) {
	for _, field := range []string{
		"schema_version: 2", "rules: []", "fingerprints: []", "recognition: {rule_ids: [rule]}",
		"endpoints: []", "address: 192.0.2.1", "version: '1.2'", "port: 22",
		"subtype: application", "model: 123", "name: Duplicate", "aliases: [a, a]",
		"relations: {parent: ''}", "relations: {ships_with: [one, one]}",
		"relations: {unknown: [other]}", "---\n" + example,
	} {
		_, err := Decode([]byte(example + field + "\n"))
		require.Error(t, err, field)
	}
	for _, change := range [][2]string{
		{"hardware", "platform"}, {"hardware", "product"}, {"hardware", "generic"},
		{"hardware", "firmware"}, {"hardware", "software\nmodel: XYZ"},
		{"id: speaker", "id: Speaker!"}, {"vendor: Northstar", "vendor: '  '"},
		{"provider: example", "provider: example, rules: []"},
	} {
		_, err := Decode([]byte(strings.Replace(example, change[0], change[1], 1)))
		require.Error(t, err, change)
	}
}

func TestReferenceIntegrity(t *testing.T) {
	system := strings.NewReplacer("hardware", "os", "speaker", "system").Replace(example)
	for _, tc := range []struct{ path, data, problem string }{
		{"hardware/renamed.yaml", example, "expected hardware/speaker.yaml"},
		{"os/speaker.yaml", strings.Replace(example, "hardware", "os", 1), "duplicate ID"},
		{"hardware/other.yaml", "relations: {parent: missing}", "existing hardware"},
		{"hardware/other.yaml", "relations: {runs_on: [missing]}", "runs_on[0]"},
		{"hardware/other.yaml", "relations: {ships_with: [other]}", "ships_with[0]"},
		{"hardware/other.yaml", "relations: {parent: other}", "cycle"},
		{"hardware/other.yaml", "relations: {parent: system}", "existing hardware"},
	} {
		data := tc.data
		if strings.HasPrefix(data, "relations:") {
			data = strings.Replace(example, "id: speaker", "id: other", 1) + data
		}
		_, err := Load(fstest.MapFS{
			"hardware/speaker.yaml": {Data: []byte(example)},
			"os/system.yaml":        {Data: []byte(system)},
			tc.path:                 {Data: []byte(data)},
		})
		require.ErrorContains(t, err, tc.problem)
	}
}

func TestHardwareOSProduct(t *testing.T) {
	system := strings.NewReplacer("hardware", "os", "speaker", "system").Replace(example)
	_, err := Decode([]byte(system + "os_product: system"))
	require.Error(t, err)
	for _, target := range []string{"missing", "speaker", "system"} {
		_, err := Load(fstest.MapFS{
			"hardware/speaker.yaml": {Data: []byte(example + "os_product: " + target)},
			"os/system.yaml":        {Data: []byte(system)},
		})
		if target == "system" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "existing OS product")
		}
	}
}

func TestParentChain(t *testing.T) {
	files := fstest.MapFS{}
	for name, parent := range map[string]string{"speaker": "mini", "mini": "wave", "wave": "mini"} {
		data := strings.Replace(example, "id: speaker", "id: "+name, 1)
		files["hardware/"+name+".yaml"] = &fstest.MapFile{Data: []byte(data + "relations: {parent: " + parent + "}")}
	}
	_, err := Load(files)
	require.ErrorContains(t, err, "parent cycle")
}

func TestAmbiguousAliases(t *testing.T) {
	mini := strings.NewReplacer("speaker", "mini", "Speaker", "Mini").Replace(example)
	system := strings.NewReplacer("hardware", "os", "speaker", "system").Replace(example)
	for _, alias := range []string{"speaker", " SPEAKER ", " Mini ", "MINI-1", "system"} {
		_, err := Load(fstest.MapFS{
			"hardware/speaker.yaml": {Data: []byte(example + "aliases: [Mini-1]")},
			"hardware/mini.yaml": {Data: []byte(mini +
				"aliases: ['" + alias + "']")},
			"os/system.yaml": {Data: []byte(system)},
		})
		require.ErrorContains(t, err, "alias", alias)
	}
}

func TestHardwareParentVendor(t *testing.T) {
	other := strings.NewReplacer("speaker", "mini", "Northstar", "Other").Replace(example)
	_, err := Load(fstest.MapFS{
		"hardware/speaker.yaml": {Data: []byte(example)},
		"hardware/mini.yaml":    {Data: []byte(other + "relations: {parent: speaker}")},
	})
	require.ErrorContains(t, err, "vendor")
}
