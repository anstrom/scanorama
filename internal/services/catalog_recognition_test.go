package services

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productrules"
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
		case "brand", "brand_id", "device_id", "ambiguous_models", "inferred_type":
		case "model_hints":
			var ids []string
			require.NoError(t, node.Decode(&ids))
			for _, id := range ids {
				has(id, "model")
			}
		case "identifiers":
			var family struct{ Models []struct{ Product string } }
			require.NoError(t, node.Decode(&family))
			has(device["device_id"].Value, "identifier")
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
		checkStructuredPaths(t, &d)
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
	for id, code := range map[string]string{
		"apple-ipad": "iPad99,1", "apple-watch": "Watch99,1",
	} {
		family := paths(id)
		i := slices.IndexFunc(family, func(p identity.RecognitionPath) bool { return p.Source == "identifier" })
		require.NotEqual(t, -1, i, id)
		hint := family[i]
		assert.True(t, hint.SuggestionOnly, id)
		assert.Equal(t, "mdns.device", hint.Signal, id)
		require.Len(t, hint.Conditions, 1)
		match := hint.Conditions[0]
		assert.Equal(t, "model", match.Field)
		assert.Equal(t, "regex", match.Operator)
		require.Len(t, match.Values, 1)
		assert.Regexp(t, match.Values[0], code)
		assert.NotRegexp(t, match.Values[0], code+" extra")
	}
	for id, code := range map[string]string{"apple-mac": "macBOOKair99,1", "apple-homepod": "AudioAccessory99,1"} {
		family := paths(id)
		i := slices.IndexFunc(family, func(p identity.RecognitionPath) bool {
			return p.Source == "reported_model" && p.Signal == "mdns.device" && p.SuggestionOnly
		})
		require.NotEqual(t, -1, i, id)
		require.Len(t, family[i].Conditions, 3)
		match, unmapped, maker := family[i].Conditions[0], family[i].Conditions[1], family[i].Conditions[2]
		assert.Equal(t, "model", match.Field)
		assert.Equal(t, "regex", match.Operator)
		require.Len(t, match.Values, 1)
		assert.Regexp(t, match.Values[0], code)
		assert.NotRegexp(t, match.Values[0], code+" extra")
		assert.Equal(t, "model_code", unmapped.Field)
		assert.Equal(t, "unmapped", unmapped.Operator)
		assert.Equal(t, "adapter_vendor", maker.Field)
		assert.Equal(t, "if_known_brand", maker.Operator)
		assert.Contains(t, maker.Values, "Apple")
		assert.Contains(t, maker.Values, "Apple Inc.")
	}
	assert.Contains(t, paths("google-chromecast"), identity.RecognitionPath{Source: "reply", Signal: "mdns.service",
		Conditions: []identity.RecognitionCondition{
			{Field: "model", Operator: "exact", Values: []string{"Chromecast Ultra"}},
			{Field: "type", Operator: "exact", Values: []string{"_googlecast._tcp"}},
		}})
	assert.Contains(t, paths("espressif-esp8266"), identity.RecognitionPath{Source: "name", SuggestionOnly: true,
		Conditions: []identity.RecognitionCondition{
			{Field: "network_name", Operator: "regex", Values: []string{"^esp_(?P<mac>[0-9a-f]{6})$"}},
			{Field: "adapter_vendor", Operator: "exact",
				Values: []string{"Espressif Inc.", "Espressif Systems (Singapore) Pte. Ltd"}},
			{Field: "mac", Operator: "suffix_capture", Values: []string{"mac"}},
		}})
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
		"wiim-pro": "reported_model", "plejd-gateway": "name", "contiki": "os_name"} {
		assert.True(t, slices.ContainsFunc(paths(id), func(p identity.RecognitionPath) bool {
			return p.Source == source && !p.SuggestionOnly
		}), id)
	}
}

func checkStructuredPaths(t *testing.T, d *CatalogDetail) {
	t.Helper()
	for j := range d.StructuredRules {
		rule := &d.StructuredRules[j]
		want := identity.RecognitionPath{Source: "report", Scope: rule.Scope, Signal: rule.Signal,
			Conditions: []identity.RecognitionCondition{{
				Field: rule.Field, Operator: "exact", Values: []string{rule.Exact}}}}
		if rule.Signal == "mdns-service" {
			require.Equal(t, "listener", rule.Scope)
			require.Contains(t, productrules.Builtin().MDNS, rule.Exact)
			want.Conditions = append(want.Conditions, identity.RecognitionCondition{
				Field: "port_state", Operator: "exact", Values: []string{"open"}})
		} else if capability.ReportsUDPSoftware(rule.Signal) {
			require.Equal(t, "listener", rule.Scope)
			want.Source = rule.Signal
			want.Conditions[0].Field = "udp_reply_port"
		}
		assert.Contains(t, d.Recognition, want, d.Product.ID)
	}
}
