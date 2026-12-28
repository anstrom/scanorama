package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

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
		"TV": "", "AudioAccessory5,1": "", "AirPlay": "", "AppleTV0,0": "", "iPhone15": "",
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
	_, err := LoadDeviceRecognition([]byte(entry))
	require.NoError(t, err)
	for old, replacement := range map[string]string{
		"mdns.device": "lab.service", "field: model": "field: bogus", "AppleTV[0-9]+,[0-9]+": "[",
		"apple-tv-hd": "apple-iphone-15", "AppleTV5,3": "iPhone15,4",
		`["AppleTV5,3"]`: `["AppleTV5,3","AppleTV5,3"]`,
	} {
		_, err := LoadDeviceRecognition([]byte(strings.Replace(entry, old, replacement, 1)))
		require.Error(t, err, old)
	}
}
