package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNameHintSnapshot(t *testing.T) {
	rules, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	require.Empty(t, rules.ModelCandidates("unrelated.local"))
	matches := rules.ModelCandidates("USW-Flex-2.local")
	require.Len(t, matches, 1)
	match := matches[0]
	require.Equal(t, "ubiquiti-usw-flex", rules.HardwareID(match))
	matches[0] = ModelMatch{}
	require.Equal(t, match, rules.ModelCandidates("USW-Flex")[0])
}

func TestBundledHintTargets(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for match, id := range r.targets {
		hardware, err := r.Resolve(match)
		require.NoError(t, err, id)
		assert.Equal(t, id, hardware.ID)
		if vendor := r.Vendor(match.DeviceID); vendor != "" {
			assert.Equal(t, vendor, hardware.Vendor)
		}
		if match.Model != "" {
			assert.Equal(t, match.Model, hardware.Model)
		}
		if match.Model != "" || match.DeviceID == id {
			choice, ok := r.Selection(match)
			require.True(t, ok)
			require.Equal(t, hardware, choice)
		}
	}
	models := r.Models("devialet")
	require.Contains(t, models, "Phantom 108 dB")
	models[0] = "edited"
	assert.NotEqual(t, "edited", r.Models("devialet")[0])
}

func TestDeviceHintsInvalidConfiguration(t *testing.T) {
	const one = "version: 1\ndevices:\n  - device_id: device\n    brand: Example\n    "
	for _, data := range []string{
		"version: 2", "version: 1\ndevices: []", one + "extra: bad",
		one + "model_hints: ['']",
		one + "model_hints: [../test]",
		one + "model_hints: [x, y]",
		one + "brand_hints: [{product: test, device_type: unknown, pattern: ABC}]",
		one + "brand_hints: [{product: test, device_type: printer, pattern: '['}]",
	} {
		_, err := LoadDeviceRecognition([]byte(data))
		require.Error(t, err, data)
	}
}

func TestDeviceHintsRejectMissingTargetAndAmbiguousBrand(t *testing.T) {
	rules, err := LoadDeviceRecognition([]byte(`version: 1
devices:
  - device_id: denon
    brand: Denon
    brand_hints: [{product: denon, device_type: printer, pattern: 'ABC'}]
  - device_id: marantz
    brand: Marantz
    brand_hints: [{product: marantz, device_type: printer, pattern: 'ABC'}]
`))
	require.NoError(t, err)
	assert.Empty(t, rules.MatchBrandName("printer", "ABC"))
	_, err = rules.Resolve(ModelMatch{})
	require.Error(t, err)
	for _, id := range []string{"missing", "plex", "synology-dsm", "apple-tv", "devialet-dione", "apple-iphone-15"} {
		_, err = LoadDeviceRecognition([]byte(`version: 1
devices:
  - device_id: apple-tv
    brand: Apple
    model_hints: [` + id + "]"))
		require.Error(t, err, id)
	}
}

func TestBrandHintRequiresHardware(t *testing.T) {
	// Match the vendor and leave the model empty for both targets. A separate
	// device key keeps the family check from rejecting DSM for another reason.
	const hints = `version: 1
devices:
  - device_id: synology-brand
    brand: Synology
    brand_hints: [{product: synology-diskstation, device_type: nas, pattern: 'ABC'}]
`
	_, err := LoadDeviceRecognition([]byte(hints))
	require.NoError(t, err)
	_, err = LoadDeviceRecognition([]byte(strings.Replace(hints, "synology-diskstation", "synology-dsm", 1)))
	require.ErrorContains(t, err, "invalid hardware target")
}

func TestIssuerIsolation(t *testing.T) {
	const hints = `version: 1
devices:
  - device_id: denon
    brand: Denon
    brand_hints:
      - {source: cert_issuer, product: denon, device_type: printer, pattern: 'Alpha CA'}
  - device_id: marantz
    brand: Marantz
    brand_hints:
      - {source: cert_issuer, product: marantz, device_type: printer, pattern: 'Beta CA'}
`
	r, err := LoadDeviceRecognition([]byte(hints))
	require.NoError(t, err)
	assert.Empty(t, r.MatchBrandName("printer", "Alpha CA"))
	id, ok := r.IssuerBrand("printer", []string{"Alpha CA", "Beta CA"})
	assert.False(t, ok)
	assert.Empty(t, id)
	id, ok = r.IssuerBrand("printer", []string{"Alpha CA.evil", "Beta CA"})
	assert.True(t, ok)
	assert.Equal(t, "marantz", id)
	_, err = LoadDeviceRecognition([]byte(strings.ReplaceAll(hints, "cert_issuer", "unreviewed")))
	require.Error(t, err)
}

func TestCorporationMapping(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	assert.Equal(t, "wiim", r.CorporationFor("tv_media", []string{" WWW.LINKPLAY.COM "}).Suggest)
	assert.Empty(t, r.CorporationFor("tv_media", []string{"www.linkplay.com.example"}))
	assert.Empty(t, r.CorporationFor("tv_media", []string{"Sound United", "Linkplay"}))
	assert.Empty(t, r.CorporationFor("server", []string{"Linkplay"}))
	assert.Empty(t, r.CorporationFor("tv_media", []string{"Sound United"}).Suggest)
	for old, replacement := range map[string]string{
		"suggest: wiim":           "suggest: denon",
		"issuers: [Sound United]": "issuers: [Linkplay]",
		"brands: [WiiM]":          "brands: []",
	} {
		_, err := LoadDeviceRecognition([]byte(strings.Replace(string(deviceHintYAML), old, replacement, 1)))
		require.Error(t, err)
	}
}
