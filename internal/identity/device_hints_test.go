package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNameHintsReadOnlyWinningHardware(t *testing.T) {
	const names = `version: 1
devices:
  - device_id: ubiquiti
    brand: Ubiquiti
    model_hints:
      - {label: USW-Flex, product: ubiquiti-usw-flex}
      - {label: UDM-Pro, product: ubiquiti-udm-pro}
`
	var reads []string
	rules, err := loadDeviceRecognition([]byte(names), func(name string) ([]byte, error) {
		reads = append(reads, name)
		return bundled.ReadFile(name)
	})
	require.NoError(t, err)
	assert.Empty(t, rules.ModelCandidates("unrelated.local"))
	matches := rules.ModelCandidates("USW-Flex-2.local")
	require.Len(t, matches, 1)
	match := matches[0]
	assert.Equal(t, "ubiquiti-usw-flex", rules.HardwareID(match))
	assert.Empty(t, reads)
	for range 2 {
		p, err := rules.Resolve(match)
		require.NoError(t, err)
		assert.Equal(t, Hardware{ID: "ubiquiti-usw-flex", Vendor: "Ubiquiti", Model: "USW-Flex"}, p)
	}
	assert.Equal(t, []string{"assets/catalog/hardware/ubiquiti-usw-flex.yaml"}, reads)
	matches[0] = ModelMatch{}
	assert.Equal(t, match, rules.ModelCandidates("USW-Flex")[0])
}

func TestBundledHintTargets(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for match, id := range r.targets {
		hardware, err := r.Resolve(match)
		require.NoError(t, err, id)
		assert.Equal(t, id, hardware.ID)
		assert.Equal(t, r.Vendor(match.DeviceID), hardware.Vendor)
		assert.Equal(t, match.Model, hardware.Model)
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
		one + "model_hints: [{label: '', product: test}]",
		one + "model_hints: [{label: Test, product: ../test}]",
		one + "model_hints: [{label: Test, product: x}, {label: Test, product: y}]",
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
  - device_id: first
    brand: Alpha
    brand_hints: [{product: first, device_type: printer, pattern: 'ABC'}]
    model_hints: [{product: missing, label: Example}]
  - device_id: second
    brand: Beta
    brand_hints: [{product: second, device_type: printer, pattern: 'ABC'}]
`))
	require.NoError(t, err)
	assert.Empty(t, rules.MatchBrandName("printer", "ABC"))
	matches := rules.ModelCandidates("Example")
	require.Len(t, matches, 1)
	_, err = rules.Resolve(matches[0])
	require.Error(t, err)
	_, err = rules.Resolve(ModelMatch{})
	require.Error(t, err)
}
