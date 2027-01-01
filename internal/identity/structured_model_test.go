package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/structured"
)

const structuredDevices = `version: 1
devices:
  - device_id: ubiquiti
    brand: Ubiquiti
    model_hints: [ubiquiti-usw-flex]
    structured_hints:
      - id: lab-flex
        product: ubiquiti-usw-flex
        match:
          source: lab.device
          fields: {platform: sample, chipset: demo, board: first}
      - id: lab-pro
        product: ubiquiti-udm-pro
        match:
          source: lab.device
          fields: {platform: sample, chipset: demo, board: second}
      - id: independent
        product: ubiquiti-udm-pro
        match:
          source: lab.second
          fields: {board: sample}
`

func TestStructuredModel(t *testing.T) {
	r, err := LoadDeviceRecognition([]byte(structuredDevices))
	require.NoError(t, err)
	assert.Equal(t, []string{"USW-Flex", "UDM-Pro", "U6-LR", "UDR7"}, r.Models("ubiquiti"), "hinted models first")
	assert.Empty(t, r.ModelCandidates("UDM-Pro"), "a structured-only model must not create a name hint")
	first := structured.Reply{Source: "lab.device",
		Fields: map[string]string{"platform": "sample", "chipset": "demo", "board": "first"}}
	second := structured.Reply{Source: first.Source,
		Fields: map[string]string{"platform": "sample", "chipset": "demo", "board": "second"}}
	independent := structured.Reply{Source: "lab.second", Fields: map[string]string{"board": "sample"}}
	for _, tc := range []struct {
		replies                []structured.Reply
		model, source, product string
	}{
		{[]structured.Reply{first}, "USW-Flex", first.Source, "ubiquiti-usw-flex"},
		{[]structured.Reply{second}, "UDM-Pro", second.Source, "ubiquiti-udm-pro"},
		{[]structured.Reply{independent, second}, "UDM-Pro", second.Source, "ubiquiti-udm-pro"},
		{[]structured.Reply{second, independent}, "UDM-Pro", second.Source, "ubiquiti-udm-pro"},
	} {
		match, source, ok := r.StructuredModel(tc.replies)
		require.True(t, ok)
		assert.Equal(t, ModelMatch{DeviceID: "ubiquiti", Model: tc.model}, match)
		assert.Equal(t, tc.source, source)
		assert.Equal(t, tc.product, r.HardwareID(match))
	}
	for _, replies := range [][]structured.Reply{{first, second}, {first, independent}, {independent, first}} {
		match, source, ok := r.StructuredModel(replies)
		assert.False(t, ok)
		assert.Empty(t, source)
		assert.Empty(t, match)
	}
	partial := []structured.Reply{
		{Source: first.Source, Fields: map[string]string{"board": "first"}},
		{Source: first.Source, Fields: map[string]string{"platform": "sample", "chipset": "demo"}},
		{Source: "lab.service", Fields: first.Fields},
	}
	match, source, ok := r.StructuredModel(partial)
	assert.True(t, ok)
	assert.Empty(t, source)
	assert.Empty(t, match)
}

func TestInvalidStructuredHints(t *testing.T) {
	for _, tc := range []struct{ old, replacement string }{
		{"id: lab-flex", "id: INVALID"},
		{"id: lab-flex", "id: 123"},
		{"id: lab-flex", "id: lab-pro"},
		{"board: second", "board: first"},
		{"chipset: demo, board: second", "chipset: demo"},
		{"product: ubiquiti-udm-pro", "product: missing"},
		{"product: ubiquiti-udm-pro", "product: ubiquiti"},
		{"product: ubiquiti-udm-pro", "product: devialet-dione"},
		{"brand: Ubiquiti", "brand: Other"},
		{"source: lab.device", "source: lab.service"},
		{"source: lab.device", "source: lab.unknown"},
		{"board: first", "unsupported: first"},
		{"board: first", "board: 12"},
		{"board: first", "board: [first, second]"},
	} {
		data := strings.Replace(structuredDevices, tc.old, tc.replacement, 1)
		require.NotEqual(t, structuredDevices, data)
		_, err := LoadDeviceRecognition([]byte(data))
		assert.Error(t, err, tc.replacement)
	}
}

func TestServiceHintNeedsTypeAndModel(t *testing.T) {
	const first = "          source: lab.device\n          fields: {platform: sample, chipset: demo, board: first}\n"
	for fields, valid := range map[string]bool{
		"{type: _airplay._tcp, model: Sample}": true,
		"{model: Sample}":                      false,
		"{type: _airplay._tcp}":                false,
	} {
		data := strings.Replace(structuredDevices, first,
			"          source: mdns.service\n          fields: "+fields+"\n", 1)
		require.NotEqual(t, structuredDevices, data)
		_, err := LoadDeviceRecognition([]byte(data))
		assert.Equal(t, valid, err == nil, "%s: %v", fields, err)
	}
}

func TestMDNSFamilyHintValidation(t *testing.T) {
	const template = `version: 1
devices:
  - device_id: adax-heater
    brand: Adax
    structured_hints:
      - id: lab-family
        product: adax-heater
        service_family: true
        match: {source: mdns.service, fields: {type: _adx._tcp}}
`
	_, err := LoadDeviceRecognition([]byte(template))
	require.NoError(t, err)
	for _, tc := range []struct{ old, replacement string }{
		{"service_family: true", "service_family: false"},
		{"type: _adx._tcp", "type: _adx._tcp, model: Sample"},
		{"type: _adx._tcp", "type: _adx"},
		{"product: adax-heater", "product: plejd-gateway"},
	} {
		_, err := LoadDeviceRecognition([]byte(strings.Replace(template, tc.old, tc.replacement, 1)))
		require.Error(t, err, tc.replacement)
	}
}

func TestUniFiBoardHint(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	require.Contains(t, r.Models("ubiquiti"), "U6-LR")
	require.Empty(t, r.ModelCandidates("U6-LR.local"))
	const source = "ubiquiti.discovery"
	for _, tc := range []struct {
		platform, chipset, board string
		want                     bool
	}{
		{"UFP-UAP-B", "MT7622_SOC", "a620", true},
		{"UFP-UAP-B", "MT7622_SOC", "ffff", false},
		{"UFP-UAP-B", "other", "a620", false},
		{"USW-Flex", "MT7622_SOC", "a620", false},
		{"UDM-Pro-Lab", "MT7622_SOC", "a620", false},
	} {
		reply := structured.Reply{Source: source, Fields: map[string]string{
			"platform": tc.platform, "chipset": tc.chipset, "board": tc.board,
		}}
		match, from, ok := r.StructuredModel([]structured.Reply{reply})
		require.True(t, ok)
		if !tc.want {
			assert.Empty(t, match, tc)
			assert.Empty(t, from, tc)
			continue
		}
		assert.Equal(t, source, from)
		assert.Equal(t, ModelMatch{DeviceID: "ubiquiti", Model: "U6-LR"}, match)
		hardware, err := r.Resolve(match)
		require.NoError(t, err)
		assert.Equal(t, Hardware{
			ID: "ubiquiti-u6-lr", Vendor: "Ubiquiti", Model: "U6-LR", Parent: "ubiquiti",
		}, hardware)
	}
}
