package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestDetectDeviceModel(t *testing.T) {
	catalog, err := identity.DefaultDeviceRecognition()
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
			assert.Equal(t, "devialet", match.DeviceID)
			assert.Equal(t, "Phantom 108 dB", match.Model)
		})
	}
}

func TestDetectDeviceBrand(t *testing.T) {
	catalog, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	in := IdentityInputs{PTRRecords: ptrRecords("HPIABC123.lan")}
	match, source := in.DetectDevice(catalog, DeviceHints{DeviceType: "printer"})
	assert.Equal(t, identity.ModelMatch{DeviceID: "hp-printers"}, match)
	assert.Equal(t, SourcePTR, source)

	in.MDNSName = strPtr("USW-Flex-2.local")
	match, source = in.DetectDevice(catalog, DeviceHints{DeviceType: "printer"})
	assert.Empty(t, match)
	assert.Empty(t, source)
}

func TestDetectDeviceCombinesHints(t *testing.T) {
	catalog, err := identity.LoadDeviceRecognition([]byte(`version: 1
devices:
  - device_id: acme
    brand: Acme
    model_hints: [{label: ReaderPlus, product: a1}, {label: SmartSpeaker, product: a2}]
    brand_hints: [{product: a3, device_type: printer, pattern: 'ACME[0-9]+'}]
  - device_id: beta
    brand: Beta
    model_hints: [{label: ReaderPlus, product: b1}, {label: SmartSpeeker, product: b2}]
`))
	require.NoError(t, err)
	const reader = "ReaderPlus"
	const acmeID = "acme"
	const betaID = "beta"
	for name, tc := range map[string]struct {
		label string
		hints DeviceHints
		want  identity.ModelMatch
	}{
		"ambiguous":        {reader, DeviceHints{}, identity.ModelMatch{}},
		"vendor alone":     {"", DeviceHints{Vendor: "Acme"}, identity.ModelMatch{}},
		"unrelated vendor": {reader, DeviceHints{Vendor: "Chipmaker"}, identity.ModelMatch{}},
		"manufacturer": {
			reader, DeviceHints{Vendor: " ACME "},
			identity.ModelMatch{DeviceID: acmeID, Model: reader},
		},
		"confirmed over vendor": {
			reader, DeviceHints{ConfirmedID: betaID, Vendor: "Acme"},
			identity.ModelMatch{DeviceID: betaID, Model: reader},
		},
		"fuzzy tie": {"SmartSpeoker", DeviceHints{}, identity.ModelMatch{}},
		"fuzzy with vendor": {
			"SmartSpeoker", DeviceHints{Vendor: "Beta"},
			identity.ModelMatch{DeviceID: betaID, Model: "SmartSpeeker"},
		},
		"shared model with brand name": {
			"ACME42", DeviceHints{DeviceType: "printer", MDNSModel: reader},
			identity.ModelMatch{DeviceID: acmeID, Model: reader},
		},
		"two distinct models": {reader, DeviceHints{MDNSModel: "SmartSpeaker"}, identity.ModelMatch{}},
		"same model qualified": {
			reader, DeviceHints{MDNSModel: "Beta-ReaderPlus"},
			identity.ModelMatch{DeviceID: betaID, Model: reader},
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := IdentityInputs{PTRRecords: ptrRecords(tc.label)}
			match, source := in.DetectDevice(catalog, tc.hints)
			assert.Equal(t, tc.want, match)
			switch {
			case tc.want.DeviceID == "":
				assert.Empty(t, source)
			case tc.hints.MDNSModel != "":
				assert.Equal(t, SourceMDNS, source)
			default:
				assert.Equal(t, SourcePTR, source)
			}
		})
	}
}

func TestStructuredDeviceSuggestionPrecedence(t *testing.T) {
	catalog, err := identity.LoadDeviceRecognition([]byte(`
version: 1
devices:
  - device_id: devialet
    brand: Devialet
    model_hints:
      - {label: Mania, product: devialet-mania}
    structured_hints:
      - id: lab-speaker
        label: Dione
        product: devialet-dione
        match: {source: lab.device, fields: {platform: Audio, board: D1}}
`))
	require.NoError(t, err)
	hints := DeviceHints{Structured: []structured.Reply{{Source: "lab.device",
		Fields: map[string]string{"platform": "Audio", "board": "D1"}}}}
	in := IdentityInputs{}
	match, source := in.DetectDevice(catalog, hints)
	assert.Equal(t, Source("lab.device"), source)
	assert.Equal(t, "devialet-dione", catalog.HardwareID(match))
	hints.ConfirmedID = "other"
	match, source = in.DetectDevice(catalog, hints)
	assert.Empty(t, match)
	assert.Empty(t, source)
	hints.ConfirmedID = "devialet"
	hints.MDNSModel = "Mania"
	match, source = in.DetectDevice(catalog, hints)
	assert.Empty(t, match)
	assert.Empty(t, source)
	hints.MDNSModel = ""
	in.PTRRecords = ptrRecords("Mania.local")
	match, source = in.DetectDevice(catalog, hints)
	assert.Empty(t, match)
	assert.Empty(t, source)
}

func TestIdentifierVendorConflict(t *testing.T) {
	catalog, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	var in IdentityInputs
	for _, code := range []string{"AppleTV3,2", "AppleTV99,1", "iPhone15,4"} {
		hints := DeviceHints{Structured: []structured.Reply{
			{Source: "mdns.device", Fields: map[string]string{"model": code}},
		}}
		for _, vendor := range []string{"", "unknown", oui.RandomizedLabel, "Apple", "Apple, Inc.", "apple inc."} {
			hints.Vendor = vendor
			match, _ := in.DetectDevice(catalog, hints)
			require.NotEmpty(t, match.DeviceID, code, vendor)
		}
		hints.Vendor = "Raspberry Pi Foundation"
		match, source := in.DetectDevice(catalog, hints)
		require.Empty(t, match)
		require.Empty(t, source)
	}
}

func TestIssuerBrandEvidence(t *testing.T) {
	rules, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct{ role, issuer, id string }{
		{"printer", "hpiABC123", "hp-printers"},
		{"printer", "HP Inc.", "hp-printers"},
		{"printer", "HPIABC123.example", ""},
		{"printer", "Public Web CA", ""},
		{"router", "UniFi.local", "ubiquiti"},
		{"server", "UniFi.local", ""},
		{"tv_media", "Sound United", ""},
		{"tv_media", "Sound United CA", ""},
	} {
		hints := DeviceHints{DeviceType: tc.role, CertIssuers: []string{tc.issuer, tc.issuer}}
		var in IdentityInputs
		match, from := in.DetectDevice(rules, hints)
		require.Equal(t, identity.ModelMatch{DeviceID: tc.id}, match, tc.issuer)
		if tc.id != "" {
			require.Equal(t, Source("cert_issuer"), from)
		}
	}
	in := IdentityInputs{MDNSName: strPtr("USW-Flex.local")}
	hints := DeviceHints{DeviceType: "printer", CertIssuers: []string{"HPI123ABC"}}
	match, _ := in.DetectDevice(rules, hints)
	require.Empty(t, match)
}

func TestCompanyDoesNotOverrideDeviceEvidence(t *testing.T) {
	r, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	in := IdentityInputs{MDNSName: strPtr("WiiM-Pro.local")}
	for _, issuer := range []string{"www.linkplay.com", "WiiM Pro"} {
		match, from := in.DetectDevice(r, DeviceHints{DeviceType: "tv_media", CertIssuers: []string{issuer}})
		require.Equal(t, "wiim-pro", match.DeviceID)
		require.Equal(t, SourceMDNS, from)
	}
	in = IdentityInputs{MDNSName: strPtr("Denon-AVC-X4800H.local")}
	match, _ := in.DetectDevice(r, DeviceHints{DeviceType: "tv_media", CertIssuers: []string{"www.linkplay.com"}})
	require.Equal(t, "denon", match.DeviceID)
}

func TestConfirmedBrandAllowsLinkedModel(t *testing.T) {
	r, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	in := IdentityInputs{MDNSName: strPtr("WiiM-Pro.local")}
	for _, id := range []string{"wiim", "wiim-pro"} {
		for _, issuer := range []string{"", "www.linkplay.com", "WiiM Pro"} {
			match, source := in.DetectDevice(r, DeviceHints{
				ConfirmedID: id, DeviceType: "tv_media", CertIssuers: []string{issuer},
			})
			require.Equal(t, "wiim-pro", r.HardwareID(match), id, issuer)
			require.Equal(t, SourceMDNS, source)
		}
	}
	require.False(t, r.Covers("apple-tv", "apple-iphone"))
}
