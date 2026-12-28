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
    model_hints: [{label: USW-Flex, product: ubiquiti-usw-flex}]
    structured_hints:
      - id: lab-flex
        label: USW-Flex
        product: ubiquiti-usw-flex
        match:
          source: lab.device
          fields: {platform: sample, chipset: demo, board: first}
      - id: lab-pro
        label: UDM-Pro
        product: ubiquiti-udm-pro
        match:
          source: lab.device
          fields: {platform: sample, chipset: demo, board: second}
      - id: independent
        label: UDM-Pro
        product: ubiquiti-udm-pro
        match:
          source: lab.second
          fields: {board: sample}
`

func TestStructuredModel(t *testing.T) {
	r, err := LoadDeviceRecognition([]byte(structuredDevices))
	require.NoError(t, err)
	assert.Equal(t, []string{"USW-Flex", "UDM-Pro"}, r.Models("ubiquiti"))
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
		{"product: ubiquiti-udm-pro", "product: ubiquiti-usw-flex"},
		{"label: UDM-Pro", "label: USW-Flex"},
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
