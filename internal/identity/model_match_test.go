package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelCandidates(t *testing.T) {
	catalog, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct{ label, product, model string }{
		{"USW-Flex-2", "ubiquiti", "USW-Flex"},
		{"Ubiquiti_USW_Flex.local.", "ubiquiti", "USW-Flex"},
		{"UDM-PRO.example", "ubiquiti", "UDM-Pro"},
		{"WiiM-Pro", "wiim-pro", "WiiM Pro"},
		{"Phantom108dB-ABC123.local", "devialet", "Phantom 108 dB"},
		{"Phantom-I-108dB", "devialet", "Phantom I 108 dB"},
		{"Phantxm108dB", "devialet", "Phantom 108 dB"},
		{"Phantxm-Reactor-600", "devialet", "Phantom Reactor 600"},
		{"Phantxm-Reactor-600-ABC123", "devialet", "Phantom Reactor 600"},
		{"PhantomVI98dB", "", ""},
		{"Phantom-VI-98dB", "", ""},
		{"Phantom109dB", "", ""},
		{"Phantom-X-108dB", "", ""},
		{"Phantom", "", ""},
		{"USW-Flex-Office", "", ""},
		{"USW-FlexMini", "", ""},
		{"some.USW-Flex.local", "", ""},
		{"USW-Flax", "", ""},
		{"*.USW-Flex.local", "", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got := catalog.ModelCandidates(tc.label)
			if tc.product == "" {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, []ModelMatch{{DeviceID: tc.product, Model: tc.model}}, got)
		})
	}
}

func TestMatchBrandNameEmbedded(t *testing.T) {
	catalog, err := DefaultDeviceRecognition()
	require.NoError(t, err)

	for _, test := range []struct {
		name, deviceType, label, want string
	}{
		{"LG TV with separators", "tv_media", "lg-webos-tv.local", "lg"},
		{"LG TV on unrelated device", "server", "LGwebOSTV", ""},
		{"webOS without LG", "tv_media", "webOSTV", ""},
		{"LG TV proxy", "tv_media", "LGwebOSTV-proxy", ""},
		{"Fire TV", "tv_media", "FireTV", ""},
		{"matches case-insensitively", "printer", " hPiA0b1C2.office.example. ", "hp-printers"},
		{"accepts bare label", "printer", "HPI001234", "hp-printers"},
		{"wrong device type", "server", "HPIA0B1C2.local", ""},
		{"no device type", "", "HPIA0B1C2.local", ""},
		{"ignores DNS suffix", "printer", "unit.HPIA0B1C2.local", ""},
		{"requires leftmost label", "printer", ".HPIA0B1C2.local", ""},
		{"requires exact prefix", "printer", "AHPIA0B1C2.local", ""},
		{"requires exact suffix", "printer", "HPIA0B1C2X.local", ""},
		{"requires six digits", "printer", "HPIA0B1C.local", ""},
		{"requires hexadecimal digits", "printer", "HPIZ0B1C2.local", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, catalog.MatchBrandName(test.deviceType, test.label))
		})
	}
}
