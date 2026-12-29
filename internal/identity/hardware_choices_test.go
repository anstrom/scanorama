package identity

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestHardwareChoices(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	c, err := DefaultCatalog()
	require.NoError(t, err)
	for _, tc := range []struct{ device, model, id string }{
		{"devialet", "Dione", "devialet-dione"},
		{"devialet", "Phantom 108 dB", "devialet-phantom-108-db"},
		{"lg-webos-tv", "", "lg-webos-tv"},
		{"samsung-galaxy", "", "samsung-galaxy"},
		{"samsung", "Galaxy Z Flip3 5G", "samsung-galaxy-z-flip3-5g"},
		{"samsung-galaxy", "Galaxy Z Flip3 5G", "samsung-galaxy-z-flip3-5g"},
		{"apple-iphone", "6", "apple-iphone-6"},
		{"apple-iphone", "15", "apple-iphone-15"},
		{"apple-tv", "4K (3rd generation)", "apple-tv-4k-3"},
		{"wiim", "WiiM Pro", "wiim-pro"},
		{"wiim-pro", "WiiM Pro", "wiim-pro"},
		{"wiim-pro", "", "wiim-pro"},
		{"synology-diskstation", "DS923+", "synology-ds923-plus"},
		{"plejd-gateway", "GWY-01", "plejd-gateway"},
	} {
		match := ModelMatch{DeviceID: tc.device, Model: tc.model}
		require.Equal(t, tc.id, r.HardwareID(match), tc)
		choice, err := CheckDecision(OperatorDecision{
			Action: ActionSelect, Kind: productcatalog.Hardware, Scope: HostScope(), Target: Target{ProductID: tc.id},
		}, c.ProductInfo)
		require.NoError(t, err)
		require.Equal(t, tc.id, choice.Decision().Target.ProductID)
		if tc.model != "" {
			require.Contains(t, r.Models(tc.device), tc.model)
		}
	}
	for _, device := range []string{"plex", "synology-dsm", "linkplay", "private"} {
		_, err := CheckDecision(OperatorDecision{
			Action: ActionSelect, Kind: productcatalog.Hardware, Scope: HostScope(), Target: Target{ProductID: device},
		}, c.ProductInfo)
		require.Error(t, err, device)
	}
	for _, m := range []ModelMatch{
		{DeviceID: "devialet"}, {DeviceID: "devialet", Model: "Phantxm 108 dB"},
		{DeviceID: "lg", Model: "Unlisted"}, {DeviceID: "apple-tv", Model: "15"},
		{DeviceID: "apple-iphone", Model: "4K (3rd generation)"}, {DeviceID: "wiim", Model: "Custom"},
	} {
		label := strings.TrimSpace(r.Vendor(m.DeviceID) + " " + m.Model)
		choice, err := CheckDecision(OperatorDecision{
			Action: ActionSelect, Kind: productcatalog.Hardware, Scope: HostScope(), Target: Target{Label: label},
		}, c.ProductInfo)
		require.NoError(t, err)
		require.Equal(t, Target{Label: label}, choice.Decision().Target)
		require.Empty(t, r.HardwareID(m))
	}
	for _, name := range []string{"DS923+", "GWY-01", "iPhone 15", "U6-LR"} {
		require.Empty(t, r.ModelCandidates(name), name)
	}
}

// Preserve the reviewed labels in the hardware picker even when more
// models or manual choices are added.
func TestBundledProductModelLabels(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	data, err := os.ReadFile("testdata/hardware-models.json")
	require.NoError(t, err)
	var expected map[string][]string
	require.NoError(t, json.Unmarshal(data, &expected))
	for family, labels := range expected {
		require.Subset(t, r.Models(family), labels, family)
		for _, model := range labels {
			require.NotEmpty(t, r.HardwareID(ModelMatch{DeviceID: family, Model: model}), model)
		}
	}
}

func TestEveryPickerTarget(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	c, err := DefaultCatalog()
	require.NoError(t, err)
	for id, models := range r.choices {
		for _, label := range models {
			h, err := r.Resolve(ModelMatch{DeviceID: id, Model: label})
			require.NoError(t, err)
			p, ok := c.Product(h.ID)
			require.True(t, ok)
			require.Equal(t, productcatalog.Hardware, p.Kind)
			require.Equal(t, p.Model, label)
			require.Equal(t, p.Vendor, r.Vendor(id))
		}
	}
	for _, matches := range r.models {
		for _, match := range matches {
			require.Contains(t, r.Models(match.DeviceID), match.Model)
		}
	}
	for _, f := range r.families {
		for code, m := range f.models {
			reply := structured.Reply{Source: f.source, Fields: map[string]string{f.field: code}}
			got, _, ok := r.StructuredModel([]structured.Reply{reply})
			require.True(t, ok, code)
			require.Equal(t, code, f.key(m.code))
			require.Equal(t, m.ModelMatch, got, code)
			require.Contains(t, r.Models(m.DeviceID), m.Model)
		}
	}
}

func TestSyntheticCatalog(t *testing.T) {
	const dir = "../productcatalog/testdata/synthetic"
	root := os.DirFS(dir + "/catalog")
	rules, err := os.ReadFile(dir + "/rules.yaml")
	require.NoError(t, err)
	c, err := loadRecognitionCatalog(root, rules)
	require.NoError(t, err)
	hints, err := os.ReadFile(dir + "/device_hints.yaml")
	require.NoError(t, err)
	r, err := LoadDeviceRecognitionFS(hints, root)
	require.NoError(t, err)
	require.Len(t, r.ModelCandidates("ReaderPlus"), 2)
	m, _, ok := r.StructuredModel([]structured.Reply{
		{Source: "lab.device", Fields: map[string]string{"platform": "Demo", "board": "R1"}},
	})
	require.True(t, ok)
	require.Equal(t, "acme-reader", r.HardwareID(m))
	require.Equal(t, "beta-reader", r.HardwareID(ModelMatch{DeviceID: "beta", Model: "ReaderPlus"}))
	claims := c.Recognize(Observation{Source: "inventory", Evidence: []Evidence{
		{Signal: "hardware", Name: "Acme ReaderPlus"}, {Signal: "os", Name: "ReaderOS"},
	}})
	require.Len(t, claims, 2)
	require.Equal(t, r.HardwareID(m), claims[0].Product)
	require.Equal(t, "reader-os", claims[1].Product)
	require.Empty(t, r.HardwareID(ModelMatch{DeviceID: "wiim-pro"}))
}

func TestIsolatedHardwareChoices(t *testing.T) {
	const hints = `version: 1
devices:
  - device_id: apple-iphone
    brand: Apple
    model_hints: [local]
`
	const family = `kind: hardware
id: apple-iphone
name: Private
vendor: Apple
source: {provider: example}
`
	entry := strings.Replace(family, "apple-iphone", "local", 1) + "model: Custom\n"
	files := fstest.MapFS{
		"hardware/apple-iphone.yaml": {Data: []byte(family)},
		"hardware/local.yaml":        {Data: []byte(entry)},
	}
	local, err := LoadDeviceRecognitionFS([]byte(hints), files)
	require.NoError(t, err)
	require.Equal(t, []string{"Custom"}, local.Models("apple-iphone"))
	require.Empty(t, local.HardwareID(ModelMatch{DeviceID: "apple-iphone", Model: "6"}))
	_, err = LoadDeviceRecognitionFS([]byte(strings.Replace(hints, "local", "apple-iphone-6", 1)), files)
	require.Error(t, err)
	bundledRules, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	require.NotContains(t, bundledRules.Models("apple-iphone"), "Custom")
}

func TestBrandNeedsFamilyEvidence(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct{ role, name, brand, id string }{
		{"tv_media", "LG-webOS-TV", "lg", "lg-webos-tv"},
		{"phone", "Galaxy-Z-Flip3", "samsung", "samsung-galaxy"},
	} {
		device := r.MatchBrandName(tc.role, tc.name)
		require.Equal(t, tc.brand, device)
		match := ModelMatch{DeviceID: device}
		h, err := r.Resolve(match)
		require.NoError(t, err)
		require.Equal(t, tc.id, h.ID)
		require.Nil(t, r.byID[device], "a brand hint is not a selectable family ID")
	}
}

func TestWiiMManualSpecificity(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	for _, id := range []string{"wiim", "wiim-pro"} {
		checked, err := CheckDecision(OperatorDecision{
			Action: ActionSelect, Kind: productcatalog.Hardware, Scope: HostScope(),
			Target: Target{ProductID: id}}, c.ProductInfo)
		require.NoError(t, err)
		require.Equal(t, id, checked.Decision().Target.ProductID)
	}
}

func TestRejectInconsistentModelTargets(t *testing.T) {
	const family = `kind: hardware
id: acme
name: Acme
vendor: Acme
source: {provider: example}
`
	model := func(id string) *fstest.MapFile {
		data := strings.Replace(family, "id: acme", "id: "+id, 1) + "model: Mini\nrelations: {parent: acme}\n"
		return &fstest.MapFile{Data: []byte(data)}
	}
	files := fstest.MapFS{
		"hardware/acme.yaml":   {Data: []byte(family)},
		"hardware/first.yaml":  model("first"),
		"hardware/second.yaml": model("second"),
	}
	const hints = `version: 1
devices:
  - device_id: acme
    brand: Acme
    model_hints: [first]
`
	_, err := LoadDeviceRecognitionFS([]byte(hints), files)
	require.ErrorContains(t, err, "ambiguous model")
	_, err = LoadDeviceRecognitionFS([]byte(strings.Replace(hints, "device_id: acme", "device_id: second", 1)), files)
	require.ErrorContains(t, err, "incompatible device")
	_, err = LoadDeviceRecognitionFS([]byte(hints+`    structured_hints:
      - id: other
        product: second
        match: {source: lab.device, fields: {board: ABC}}
`), files)
	require.ErrorContains(t, err, "conflicting model")
}
