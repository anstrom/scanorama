package services

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/identity"
)

// Walk the source keys independently of the presentation code. A new kind
// of hint must have a corresponding path in the public product detail.
func TestCatalogRecognitionSources(t *testing.T) {
	view, err := BundledCatalog()
	require.NoError(t, err)
	has := func(id, source string) {
		t.Helper()
		detail, ok := view.Detail(id)
		require.True(t, ok, id)
		assert.True(t, slices.ContainsFunc(detail.Recognition, func(p identity.RecognitionPath) bool {
			return p.Source == source
		}), "%s missing %s", id, source)
	}
	data, err := os.ReadFile("../identity/assets/device_hints.yaml")
	require.NoError(t, err)
	var hints map[string]yaml.Node
	require.NoError(t, yaml.Unmarshal(data, &hints))
	for kind, node := range hints {
		switch kind {
		case "version":
		case "corporations":
			var rows []identity.Corporation
			require.NoError(t, node.Decode(&rows))
			for _, c := range rows {
				if c.Suggest != "" {
					has(c.Suggest, "corporation")
				}
			}
		case "name_hints":
			var names []struct {
				Product    string
				DeviceType string `yaml:"device_type"`
			}
			require.NoError(t, node.Decode(&names))
			for _, row := range names {
				if row.DeviceType != "" {
					has(row.Product, "brand")
				} else {
					has(row.Product, "name")
				}
			}
		case "devices":
			var devices []map[string]yaml.Node
			require.NoError(t, node.Decode(&devices))
			for _, device := range devices {
				checkDeviceSources(t, device, has)
			}
		default:
			t.Errorf("unaccounted hint group %s", kind)
		}
	}
}

func checkDeviceSources(t *testing.T, device map[string]yaml.Node, has func(string, string)) {
	t.Helper()
	for key := range device {
		node := device[key]
		switch key {
		case "brand", "brand_id", "device_id", "ambiguous_models":
		case "model_hints":
			var ids []string
			require.NoError(t, node.Decode(&ids))
			for _, id := range ids {
				has(id, "model")
			}
		case "identifiers":
			var family struct{ Models []struct{ Product string } }
			require.NoError(t, node.Decode(&family))
			for _, model := range family.Models {
				has(model.Product, "identifier")
			}
		case "structured_hints", "brand_hints":
			var hints []struct{ Product, Source string }
			require.NoError(t, node.Decode(&hints))
			for _, hint := range hints {
				switch {
				case key == "structured_hints":
					has(hint.Product, "reply")
				case hint.Source == "" || hint.Source == "hostname":
					has(hint.Product, "brand")
				default:
					has(hint.Product, hint.Source)
				}
			}
		default:
			t.Errorf("unaccounted device source %s", key)
		}
	}
}

func TestCatalogRecognitionConditions(t *testing.T) {
	view, err := BundledCatalog()
	require.NoError(t, err)
	list := view.List()
	for i := range list.Products {
		product := &list.Products[i]
		d, ok := view.Detail(product.ID)
		require.True(t, ok)
		require.NotNil(t, d.Recognition)
		for _, p := range d.Recognition {
			require.NotEmpty(t, p.Conditions)
			for _, c := range p.Conditions {
				require.NotEmpty(t, c.Field)
				require.NotEmpty(t, c.Operator)
				require.NotEmpty(t, c.Values)
			}
		}
		for j := range d.StructuredRules {
			rule := &d.StructuredRules[j]
			assert.Contains(t, d.Recognition, identity.RecognitionPath{Source: "report",
				Scope: rule.Scope, Signal: rule.Signal,
				Conditions: []identity.RecognitionCondition{{
					Field: rule.Field, Operator: "exact", Values: []string{rule.Exact}}}})
		}
		for _, rule := range d.Rules {
			assert.Contains(t, d.Recognition, identity.RecognitionPath{Source: "evidence", SuggestionOnly: true,
				Conditions: []identity.RecognitionCondition{{
					Field: string(rule.Signal), Operator: string(rule.Operator),
					Values: []string{rule.Pattern}}}})
		}
	}
	paths := func(id string) []identity.RecognitionPath {
		d, ok := view.Detail(id)
		require.True(t, ok)
		return d.Recognition
	}
	assert.Contains(t, paths("apple-iphone-6"), identity.RecognitionPath{Source: "identifier", Signal: "mdns.device",
		Conditions: []identity.RecognitionCondition{{
			Field: "model", Operator: "exact", Values: []string{"iPhone7,2"}}}})
	assert.Contains(t, paths("ubiquiti-u6-lr"), identity.RecognitionPath{Source: "reply", Signal: "ubiquiti.discovery",
		Conditions: []identity.RecognitionCondition{
			{Field: "board", Operator: "exact", Values: []string{"a620"}},
			{Field: "chipset", Operator: "exact", Values: []string{"MT7622_SOC"}},
			{Field: "platform", Operator: "exact", Values: []string{"UFP-UAP-B"}},
		}})
	for id, source := range map[string]string{"apple-iphone-6": "snmp", "gitlab": "banner", "avm-fritz-os": "os_name",
		"wiim-pro": "reported_model", "plejd-gateway": "name", "contiki": "fingerprint"} {
		assert.True(t, slices.ContainsFunc(paths(id), func(p identity.RecognitionPath) bool {
			return p.Source == source && !p.SuggestionOnly
		}), id)
	}
}
