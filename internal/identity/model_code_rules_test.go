package identity

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/productrules"
)

const syntheticCodeHints = `version: 1
devices:
  - device_id: acme
    brand: Acme
    model_hints: [acme-speaker]
`

const codeRule = `version: 1
model_codes:
  - input: network_name
    device_type: appliance
    table:
      id: acme-units
      source: https://example.com/models
      license: Apache-2.0
      pattern: '^unit-(?P<code>[a-z][0-9]+)$'
      adapter_brand: Acme
      fallback: acme
      codes:
        a70: acme-speaker
`

func TestModelCodeRulesValidate(t *testing.T) {
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	for _, tc := range []struct{ old, updated, want string }{
		{"^unit-", "unit-", "anchored pattern"},
		{"?P<code>", "?:", "named code capture"},
		{"?P<code>", "?P<mac>", "named code capture"},
		{"(?P<code>", "()(?P<code>", "named code capture"},
		{"[0-9]+", "[0-9]*", ""}, // the initial letter still guarantees a code
		{"a70:", "a70: acme-speaker\n        a70:", "already defined"},
		{"a70:", "b:", `table "acme-units": code "b" must match`},
		{"a70:", "A70:", ""},
		{"a70:", "A70: acme-speaker\n        a70:", "duplicate code"},
		{"adapter_brand: Acme", "", "network name input needs an adapter brand"},
		{"fallback: acme", "fallback: acme-speaker", "hardware family"},
		{"a70: acme-speaker", "a70: acme", ""}, // a reviewed shared code may identify only its family
		{"a70: acme-speaker", "a70: beta-speaker", `code "a70": "beta-speaker"`},
		{"a70: acme-speaker", "a70: nonexistent", `code "a70": "nonexistent"`},
		{"adapter_brand: Acme", "adapter_brand: Example", "fallback's vendor"},
		{"device_type: appliance", "device_type: radio", "valid device type"},
		{"input: network_name", "input: other", "must be network_name or mdns.device"},
		{"input: network_name", "input: mdns.device", "does not use a device type"},
		{"source: https://example.com/models", "source: example", "source must be an HTTPS URL"},
		{"license: Apache-2.0", "license: ''", "specify the source license"},
	} {
		t.Run(tc.updated, func(t *testing.T) {
			rule := strings.Replace(codeRule, tc.old, tc.updated, 1)
			_, err := LoadDeviceRecognitionFS([]byte(syntheticCodeHints), root, []byte(rule))
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}

func TestModelCodeRulesRejectRelatedTargetsInATie(t *testing.T) {
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	r, err := LoadDeviceRecognitionFS([]byte(syntheticCodeHints), root, []byte(codeRule))
	require.NoError(t, err)
	id, _, mapped := r.NameCodeProduct("appliance", "unit-A70", "Acme")
	require.Equal(t, "acme-speaker", id)
	assert.True(t, mapped)
	require.ErrorContains(t, r.indexModelCodes([]byte(codeRule)), "duplicate model code table ID")
	// The second rule points to the family for the same label.
	second := strings.NewReplacer("acme-units", "acme-other", "a70:", "a51:").Replace(codeRule)
	require.NoError(t, r.indexModelCodes([]byte(second)))
	id, fallback, mapped := r.NameCodeProduct("appliance", "unit-A70", "Acme")
	assert.False(t, mapped)
	assert.Empty(t, id)
	assert.Empty(t, fallback)
}

func TestModelCodeRecognitionPath(t *testing.T) {
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	mdns := strings.NewReplacer("network_name\n    device_type: appliance", "mdns.device",
		"acme-units", "acme-mdns").Replace(codeRule)
	r, err := LoadDeviceRecognitionFS([]byte(syntheticCodeHints), root, []byte(codeRule), []byte(mdns))
	require.NoError(t, err)
	const pattern = "^unit-(?P<code>[a-z][0-9]+)$"
	table := &RecognitionTable{
		Fallback: "acme", Source: "https://example.com/models", License: "Apache-2.0", Example: "unit-a70",
	}
	name := path("name", false,
		condition(networkName, "regex", pattern), condition("model_code", exactMatch, "a70"),
		condition(deviceRole, exactMatch, "appliance"), condition(adapterMaker, "brand", "Acme"))
	name.ModelTable = table
	assert.Contains(t, r.RecognitionPaths("acme-speaker"), name)
	report := path(reportedModel, false, condition(modelField, "regex", pattern),
		condition("model_code", exactMatch, "a70"), condition(adapterMaker, "brand", "Acme"))
	report.Signal, report.ModelTable = mdnsDeviceSource, table
	assert.Contains(t, r.RecognitionPaths("acme-speaker"), report)
	assert.Equal(t, []string{"a70"}, r.ModelCodes("acme-speaker"), "both tables list the code")
	assert.Empty(t, r.ModelCodes("acme"), "an unknown code is not a code of the family")
	for _, p := range r.RecognitionPaths("acme") {
		if p.ModelTable != nil {
			assert.Equal(t, "acme", p.ModelTable.Fallback)
			assert.Empty(t, p.ModelTable.Example, "an unknown code has no example")
		}
	}
}

func TestReportedModelCodeWithoutAdapter(t *testing.T) {
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	mdns := strings.NewReplacer("network_name\n    device_type: appliance",
		"mdns.device\n    vendor_aliases: ['Acme Inc.']",
		"      adapter_brand: Acme\n", "", "[a-z][0-9]+", "[a-z][0-9]+,[0-9]+", "a70:", "A70,1:").Replace(codeRule)
	r, err := LoadDeviceRecognitionFS([]byte(syntheticCodeHints), root, []byte(mdns))
	require.NoError(t, err)
	reply := mdnsDevice("unit-a70,1")
	assert.Equal(t, Target{ProductID: "acme-speaker"}, r.ReplyTarget(reply, ""))
	assert.Equal(t, Target{ProductID: "acme-speaker"}, r.ReplyTarget(reply, "Acme Inc."))
	assert.Empty(t, r.ReplyTarget(reply, "Example Networks"))
	assert.Equal(t, "acme", r.ReportedFamily(mdnsDevice("unit-A71,1"), ""))
	id, _, _ := r.NameCodeProduct("appliance", "unit-A70,1", "Acme")
	assert.Empty(t, id)
}

func TestAppleModelCodesAgreeWithKnownRoles(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for code, role := range productrules.Builtin().MacModels {
		target := r.ReplyTarget(mdnsDevice(code), "Apple")
		if target.ProductID == "" {
			continue // Apple also lists codes that AppleDB does not map.
		}
		model := r.byID[target.ProductID]
		want := devicetype.Workstation
		if strings.HasPrefix(model.Name, "MacBook") {
			want = devicetype.Laptop
		}
		assert.Equal(t, want, role, code)
	}
	assert.Equal(t, devicetype.TVMedia, devicetype.ModelType("AudioAccessory5,1"))
	assert.Equal(t, Target{}, r.ReplyTarget(mdnsDevice(""), "Apple"))
}

func TestLocalModelTableRefinesUnmappedNetworkNameOnly(t *testing.T) {
	const address = "192.0.2.42"
	const localModel = "local-acme-z9"
	now := time.Now().UTC()
	resolver := &Resolver{Products: func(id string) (ProductInfo, bool) {
		switch id {
		case "acme":
			return ProductInfo{Kind: productcatalog.Hardware, Name: "Acme Devices"}, true
		case localModel:
			return ProductInfo{Kind: productcatalog.Hardware, Name: "Acme Z9", Parent: "acme", Private: true}, true
		default:
			return ProductInfo{}, false
		}
	}}
	input := ResolverInput{
		Host: HostFacts{Address: address, Period: 1},
		Reports: []Report{
			{
				Kind: productcatalog.Hardware, Endpoint: Endpoint{Address: address}, Period: 1, ObservedAt: now,
				Source: "dns.reverse", Strength: StrengthAdapterName,
				Target: Target{ProductID: "acme"}, AdapterSeen: now,
			},
			{
				Kind: productcatalog.Hardware, Endpoint: Endpoint{Address: address}, Period: 1, ObservedAt: now,
				Source: "dns.reverse", Strength: StrengthPrivate,
				Target: Target{ProductID: localModel}, LocalModelTable: true,
			},
		},
	}
	unknown := resolver.Resolve(&input, now).Identity.Hardware
	assert.Equal(t, new("acme"), unknown.ProductID)
	require.Len(t, unknown.Suggestions, 1)
	assert.Equal(t, new(localModel), unknown.Suggestions[0].ProductID)
	assert.True(t, unknown.Suggestions[0].Refines)
	input.Reports[0].ModelCodeMapped = true
	mapped := resolver.Resolve(&input, now).Identity.Hardware
	assert.Equal(t, unknown.ProductID, mapped.ProductID)
	assert.Empty(t, mapped.Suggestions)
}
