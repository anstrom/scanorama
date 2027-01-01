package identity

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestReportedIdentifiers(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	const source = "mdns.device"
	reply := func(code string) structured.Reply {
		return structured.Reply{Source: source, Fields: map[string]string{"model": code}}
	}
	for code, want := range map[string]string{
		"AppleTV3,1": "apple-tv-3", "AppleTV3,2": "apple-tv-3", "AppleTV14,1": "apple-tv-4k-3",
		"AppleTV99,1": "apple-tv", "iPhone15,4": "apple-iphone-15", "iPhone16,1": "apple-iphone-15-pro",
		"iPhone99,1": "apple-iphone", "AppleTV": "", "AppleTV14,1.local": "", "AppleTV14,1 extra": "",
		"TV": "", "AudioAccessory5,1": "apple-homepod-mini", "AirPlay": "", "AppleTV0,0": "", "iPhone15": "",
	} {
		model, from, ok := r.StructuredModel([]structured.Reply{reply(code)})
		require.True(t, ok)
		require.Equal(t, want, r.HardwareID(model), code)
		if want != "" {
			require.Equal(t, source, from)
		}
		require.Empty(t, r.ModelCandidates(code), code)
	}
	require.Contains(t, r.Models("apple-tv"), "4K (3rd generation)")
	require.Contains(t, r.Models("apple-iphone"), "15")
	_, _, ok := r.StructuredModel([]structured.Reply{reply("AppleTV14,1"), reply("iPhone15,4")})
	require.False(t, ok)
	wrong := reply("AppleTV14,1")
	wrong.Source = "lab.service"
	model, _, _ := r.StructuredModel([]structured.Reply{wrong})
	require.Empty(t, model)
}

func TestIdentifierValidation(t *testing.T) {
	const entry = `version: 1
devices:
  - device_id: apple-tv
    brand: Apple
    identifiers:
      source: mdns.device
      field: model
      pattern: 'AppleTV[0-9]+,[0-9]+'
      models:
        - {product: apple-tv-hd, values: ["AppleTV5,3"]}
`
	rules, err := LoadDeviceRecognition([]byte(entry))
	require.NoError(t, err)
	require.True(t, rules.AcceptsVendor("apple-tv", "Unrelated adapter"), "vendor filtering is opt-in")
	_, err = LoadDeviceRecognition([]byte(entry + "        - {product: apple-tv-hd, values: ['AppleTV5,4']}\n"))
	require.Error(t, err, "aliases must share one model entry")
	for old, replacement := range map[string]string{
		"device_id: apple-tv":  "device_id: missing-family",
		"source: mdns.device":  "source: mdns.device\n      vendor_aliases: [Apple]",
		"field: model":         "field: model\n      vendor_aliases: [ACME, acme]",
		"product: apple-tv-hd": "product: missing-model",
		"apple-tv-hd,":         "invalid_id,",
		"mdns.device":          "lab.service", "model\n": "bogus\n", "AppleTV[0-9]+,[0-9]+": "[",
		"apple-tv-hd": "apple-iphone-15", "AppleTV5,3": "iPhone15,4",
		`["AppleTV5,3"]`: `["AppleTV5,3","AppleTV5,3"]`,
	} {
		_, err := LoadDeviceRecognition([]byte(strings.Replace(entry, old, replacement, 1)))
		require.Error(t, err, old)
	}
}

func TestIdentifierFamilyVendorPolicy(t *testing.T) {
	rules, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, aliases := range []string{"[Samsung]", "[Apple Inc., apple inc.]", "[' ']"} {
		const vendors = `["Apple, Inc.", "Apple Inc.", "Apple Inc", "Apple Computer, Inc."]`
		change := strings.Replace(string(deviceHintYAML), vendors, aliases, 1)
		_, err = LoadDeviceRecognition([]byte(change))
		require.Error(t, err, aliases)
	}
	for _, id := range []string{"apple-iphone", "apple-tv", "apple-mac", "apple-homepod"} {
		require.True(t, rules.IsFamily(id))
		for _, vendor := range []string{"Apple", " apple, INC. ", "", "unknown", oui.RandomizedLabel} {
			require.True(t, rules.AcceptsVendor(id, vendor), "%s vendor %q", id, vendor)
		}
		require.False(t, rules.AcceptsVendor(id, "Raspberry Pi Foundation"))
	}
	require.False(t, rules.IsFamily("ubiquiti"))
	require.True(t, rules.AcceptsVendor("ubiquiti", "Unrelated adapter"))
}

func TestIdentifierFamilyFromPluginBoard(t *testing.T) {
	const config = `version: 1
devices:
  - device_id: lab-router
    brand: Lab
    identifiers:
      source: lab.device
      field: board
      pattern: 'RX-[0-9]+[AB]'
      vendor_aliases: ["Lab Networks"]
      models:
        - {product: lab-router-mini, values: ["RX-7A", "RX-7B"]}
`
	catalog := map[string]string{
		"assets/catalog/hardware/lab-router.yaml": `
kind: hardware
id: lab-router
vendor: Lab
name: Lab Router
source: {provider: scanorama}
`,
		"assets/catalog/hardware/lab-router-mini.yaml": `
kind: hardware
id: lab-router-mini
vendor: Lab
name: Lab Router Mini
model: Mini
relations: {parent: lab-router}
source: {provider: scanorama}
`,
	}
	files := fstest.MapFS{}
	for name, data := range catalog {
		files[strings.TrimPrefix(name, "assets/catalog/")] = &fstest.MapFile{Data: []byte(data)}
	}
	rules, err := LoadDeviceRecognitionFS([]byte(config), files)
	require.NoError(t, err)
	for board, want := range map[string]string{
		"RX-7A": "lab-router-mini", "RX-7B": "lab-router-mini", "RX-8A": "lab-router", "RX-7": "",
	} {
		reply := structured.Reply{Source: "lab.device", Fields: map[string]string{"board": board}}
		match, _, consistent := rules.StructuredModel([]structured.Reply{reply})
		require.True(t, consistent)
		require.Equal(t, want, rules.HardwareID(match), board)
	}
	require.True(t, rules.AcceptsVendor("lab-router", "Lab Networks"))
	require.False(t, rules.AcceptsVendor("lab-router", "Other"))
	require.Equal(t, []string{"Mini"}, rules.Models("lab-router"))
}
