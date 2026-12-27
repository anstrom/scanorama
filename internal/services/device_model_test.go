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
			match, source := tc.in.DetectDevice(catalog, DeviceHints{})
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

func TestDetectDeviceBrand(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	in := IdentityInputs{PTRRecords: ptrRecords("HPIABC123.lan")}
	match, source := in.DetectDevice(catalog, DeviceHints{DeviceType: "printer"})
	assert.Equal(t, products.ModelMatch{ProductID: "hp-printers"}, match)
	assert.Equal(t, SourcePTR, source)

	in.MDNSName = strPtr("USW-Flex-2.local")
	match, source = in.DetectDevice(catalog, DeviceHints{DeviceType: "printer"})
	assert.Empty(t, match)
	assert.Empty(t, source)
}

func TestDetectDeviceCombinesHints(t *testing.T) {
	catalog, err := products.Load(map[string][]byte{
		"products/acme.yaml": []byte(`schema_version: 1
kind: product
id: acme
name: Acme
manufacturer: Acme
models: [ReaderPlus, SmartSpeaker]
brand_hints: [{device_type: printer, pattern: 'ACME[0-9]+'}]
provenance: Synthetic
`),
		"products/beta.yaml": []byte(`schema_version: 1
kind: product
id: beta
name: Beta
manufacturer: Beta
models: [ReaderPlus, SmartSpeeker]
provenance: Synthetic
`),
	})
	require.NoError(t, err)
	const reader = "ReaderPlus"
	const acmeID = "acme"
	const betaID = "beta"
	for name, tc := range map[string]struct {
		label string
		hints DeviceHints
		want  products.ModelMatch
	}{
		"ambiguous":        {reader, DeviceHints{}, products.ModelMatch{}},
		"vendor alone":     {"", DeviceHints{Vendor: "Acme"}, products.ModelMatch{}},
		"unrelated vendor": {reader, DeviceHints{Vendor: "Chipmaker"}, products.ModelMatch{}},
		"manufacturer": {
			reader, DeviceHints{Vendor: " ACME "},
			products.ModelMatch{ProductID: acmeID, Model: reader},
		},
		"confirmed over vendor": {
			reader, DeviceHints{ConfirmedID: betaID, Vendor: "Acme"},
			products.ModelMatch{ProductID: betaID, Model: reader},
		},
		"fuzzy tie": {"SmartSpeoker", DeviceHints{}, products.ModelMatch{}},
		"fuzzy with vendor": {
			"SmartSpeoker", DeviceHints{Vendor: "Beta"},
			products.ModelMatch{ProductID: betaID, Model: "SmartSpeeker"},
		},
		"shared model with brand name": {
			"ACME42", DeviceHints{DeviceType: "printer", MDNSModel: reader},
			products.ModelMatch{ProductID: acmeID, Model: reader},
		},
		"two distinct models": {reader, DeviceHints{MDNSModel: "SmartSpeaker"}, products.ModelMatch{}},
		"same model qualified": {
			reader, DeviceHints{MDNSModel: "Beta-ReaderPlus"},
			products.ModelMatch{ProductID: betaID, Model: reader},
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := IdentityInputs{PTRRecords: ptrRecords(tc.label)}
			match, source := in.DetectDevice(catalog, tc.hints)
			assert.Equal(t, tc.want, match)
			switch {
			case tc.want.ProductID == "":
				assert.Empty(t, source)
			case tc.hints.MDNSModel != "":
				assert.Equal(t, SourceMDNS, source)
			default:
				assert.Equal(t, SourcePTR, source)
			}
		})
	}
}
