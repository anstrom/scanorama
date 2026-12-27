package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/products"
)

func TestDetectDeviceModel(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	const label = "Phantom108dB-ABC123.local"
	for name, tc := range map[string]struct {
		in   IdentityInputs
		want Source
	}{
		"mDNS before PTR": {
			IdentityInputs{MDNSName: strPtr(label), PTRRecords: ptrRecords(label)}, SourceMDNS,
		},
		"PTR despite custom name": {
			IdentityInputs{
				CustomName: strPtr("Office"), PTRRecords: ptrRecords("speaker", "Phantom-108-dB.lan."),
			}, SourcePTR,
		},
		"stored PTR": {
			IdentityInputs{Hostname: strPtr("Phantom108DB"), HostnameSource: SourcePTR}, SourcePTR,
		},
		"spaced label":          {IdentityInputs{MDNSName: strPtr("  phantom 108 dB.local. ")}, SourceMDNS},
		"unattributed hostname": {IdentityInputs{Hostname: strPtr(label)}, ""},
		"manual hostname":       {IdentityInputs{Hostname: strPtr(label), HostnameSource: SourceManual}, ""},
		"custom name":           {IdentityInputs{CustomName: strPtr(label)}, ""},
		"not a model": {
			IdentityInputs{PTRRecords: ptrRecords("phantom", "Phantom108db-proxy", "devialet")}, "",
		},
		"not the first label": {IdentityInputs{MDNSName: strPtr("printer." + label)}, ""},
		"different model":     {IdentityInputs{PTRRecords: ptrRecords("Phantom98dB", "Phantom1080dB")}, ""},
		"missing names":       {},
	} {
		t.Run(name, func(t *testing.T) {
			match, source := tc.in.DetectDeviceModel(catalog)
			assert.Equal(t, tc.want, source)
			if tc.want == "" {
				assert.Empty(t, match)
				return
			}
			assert.Equal(t, "devialet", match.ProductID)
			assert.Equal(t, "Phantom 108 dB", match.Model)
		})
	}
}
