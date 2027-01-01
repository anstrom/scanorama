package identity

import (
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

func mdnsDevice(model string) structured.Reply {
	return structured.Reply{Source: "mdns.device", Fields: map[string]string{"model": model}}
}

func TestReplyTarget(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	unifi := structured.Reply{Source: "ubiquiti.discovery", Fields: map[string]string{
		"platform": "UFP-UAP-B", "chipset": "MT7622_SOC", "board": "a620",
	}}
	for name, tc := range map[string]struct {
		reply  structured.Reply
		vendor string
		want   Target
	}{
		"model code":              {mdnsDevice("iPhone15,4"), "", Target{ProductID: "apple-iphone-15"}},
		"unknown code of a model": {mdnsDevice("iPhone99,9"), "Apple", Target{Label: "iPhone99,9"}},
		"another manufacturer":    {mdnsDevice("iPhone15,4"), "Example Networks", Target{}},
		"model name":              {mdnsDevice("WiiM Pro"), "", Target{ProductID: "wiim-pro"}},
		"model with a suffix":     {mdnsDevice("WiiM Pro Plus Receiver"), "", Target{ProductID: "wiim-pro-plus"}},
		"unlisted model":          {mdnsDevice("MacBookPro99,3"), "Apple", Target{Label: "MacBookPro99,3"}},
		"model with a color": {mdnsDevice("iMac21,1@ECOLOR=226,226,224"), "",
			Target{ProductID: "apple-imac-24-inch-m1-2021-four-ports"}},
		"comparison only": {mdnsDevice(strings.Repeat("x", 121)), "", Target{Label: strings.Repeat("x", 121)}},
		"several fields":  {unifi, "Ubiquiti", Target{ProductID: "ubiquiti-u6-lr"}},
		"a service": {structured.Reply{Source: "mdns.service", Fields: map[string]string{
			"type": "_ipp._tcp", "model": "WiiM Pro"}}, "", Target{}},
	} {
		assert.Equal(t, tc.want, r.ReplyTarget(tc.reply, tc.vendor), name)
	}
}

func TestReplyTargetOfService(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct{ service, model, vendor, want string }{
		{"_airplay._tcp", "Denon AVC-X4800H", "D&M Holdings", "denon-avc-x4800h"},
		{"_airplay._tcp", "Phantom 108 dB", "Liteon Technology", "devialet-phantom-108-db"},
		{"_airplay._tcp", "WiiM Pro Plus Receiver", "Ampak Technology", "wiim-pro-plus"},
		{"_hap._tcp", "BSB002", "Philips Lighting BV", "signify-hue-bridge-v2"},
		{"_googlecast._tcp", "Chromecast", "Google", "google-chromecast"},
		{"_googlecast._tcp", "Chromecast Audio", "Google", "google-chromecast"},
		{"_ipp._tcp", "Chromecast Audio", "Google", ""},
		{"_googlecast._tcp", "Chromecast HD", "Google", "google-chromecast"},
		{"_ipp._tcp", "Chromecast HD", "Google", ""},
		{"_googlecast._tcp", "Chromecast Ultra", "Google", "google-chromecast"},
		{"_ipp._tcp", "Chromecast Ultra", "Google", ""},
		{"_googlecast._tcp", "Chromecast built-in", "Google", ""},
		{"_ipp._tcp", "Chromecast", "Google", ""},
		{"_googlecast._tcp", "Google Home", "Google", "google-home"},
		{"_googlecast._tcp", "Google Home Mini", "Google", "google-home"},
		{"_ipp._tcp", "Google Home Mini", "Google", ""},
		{"_googlecast._tcp", "Google Home App", "Google", ""},
		{"_ipp._tcp", "Google Home", "Google", ""},
		{"_googlecast._tcp", "SHIELD Android TV", "NVIDIA", "nvidia-shield"},
		{"_googlecast._tcp", "Android TV", "NVIDIA", ""},
		{"_ipp._tcp", "SHIELD Android TV", "NVIDIA", ""},
		{"_googlecast._tcp", "BRAVIA 4K VH2", "Sony", "sony-bravia"},
		{"_googlecast._tcp", "BRAVIA 4K GB", "Sony", "sony-bravia"},
		{"_ipp._tcp", "BRAVIA 4K GB", "Sony", ""},
		{"_googlecast._tcp", "BRAVIA 4K GB ATV3", "Sony", "sony-bravia"},
		{"_ipp._tcp", "BRAVIA 4K GB ATV3", "Sony", ""},
		{"_googlecast._tcp", "BRAVIA 4K VH21", "Sony", "sony-bravia"},
		{"_ipp._tcp", "BRAVIA 4K VH21", "Sony", ""},
		{"_googlecast._tcp", "BRAVIA 4K VH20", "Sony", ""},
		{"_ipp._tcp", "BRAVIA 4K VH2", "Sony", ""},
		{"_googlecast._tcp", "Nest Audio", "Google", "google-nest-audio"},
		{"_ipp._tcp", "Denon AVC-X4800H", "", ""},
		{"_googlecast._tcp", "WiiM Pro Receiver", "", ""},
		{"_hap._tcp", "BSB00", "", ""},
	} {
		reply := structured.Reply{Source: "mdns.service", Fields: map[string]string{
			"type": tc.service, "model": tc.model, "port": "7000",
		}}
		assert.Equal(t, Target{ProductID: tc.want}, r.ReplyTarget(reply, tc.vendor), tc.service+" "+tc.model)
	}
}

func TestUnlistedServiceModel(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	reply := structured.Reply{Source: "mdns.service", Fields: map[string]string{
		"type": "_airplay._tcp", "model": "Example Speaker",
	}}
	assert.Equal(t, Target{Label: "Example Speaker"}, r.ReplyTarget(reply, ""))
	reply.Fields["type"], reply.Fields["model"] = "_heos-audio._tcp", "Marantz Example Receiver"
	assert.Equal(t, Target{Label: "Marantz Example Receiver"}, r.ReplyTarget(reply, ""))
	reply.Fields["type"] = "_ipp._tcp"
	assert.Empty(t, r.ReplyTarget(reply, ""))
}

func TestNameProducts(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, name := range []string{"Phantom108dB-ABC123.local", "Phantom-108-dB.lan.", "  phantom 108 dB.local. "} {
		assert.Equal(t, []string{"devialet-phantom-108-db"}, r.NameProducts("", name, ""), name)
	}
	for _, name := range []string{
		"phantom", "Phantom108db-proxy", "printer.Phantom108dB-ABC123.local", "Phantom98dB", "Phantom1080dB",
	} {
		assert.Empty(t, r.NameProducts("", name, ""), name)
	}
	const dir = "../productcatalog/testdata/synthetic"
	hints, err := os.ReadFile(dir + "/device_hints.yaml")
	require.NoError(t, err)
	lab, err := LoadDeviceRecognitionFS(hints, os.DirFS(dir+"/catalog"))
	require.NoError(t, err)
	assert.Empty(t, lab.NameProducts("", "ReaderPlus", ""))
	assert.Empty(t, lab.NameProducts("", "ReaderPlus", "Chipmaker"))
	assert.Empty(t, lab.NameProducts("", "", "Acme"))
	assert.Equal(t, []string{"acme-reader"}, lab.NameProducts("", "ReaderPlus", " ACME "))
	assert.Empty(t, lab.NameProducts("", "SmartSpeoker", ""))
	assert.Equal(t, []string{"beta-speaker"}, lab.NameProducts("", "SmartSpeoker", "Beta"))
	assert.Equal(t, []string{"beta-reader"}, lab.NameProducts("", "Beta-ReaderPlus", ""))
	assert.False(t, lab.CorroboratesName("", "Beta-ReaderPlus-2.example", "Beta Labs", "beta-reader"))
	assert.True(t, lab.CorroboratesName("", "Beta-ReaderPlus.example", "Beta Labs", "beta-reader"))
	assert.False(t, lab.CorroboratesName("", "Beta-ReaderPlus.example", "Alphabeta Labs", "beta-reader"))
	assert.False(t, lab.CorroboratesName("", "SmartSpeoker", "Beta", "beta-speaker"))
}

func TestCertificateProducts(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		role, issuer string
		names        []string
		want         []string
	}{
		"printer issuer code":    {"printer", "hpiABC123", nil, []string{"hp-printers"}},
		"issuer is no hostname":  {"printer", "HPIABC123.example", nil, nil},
		"router issuer":          {"router", "UniFi.local", nil, []string{"ubiquiti"}},
		"wrong role":             {"server", "UniFi.local", nil, nil},
		"issuer":                 {"printer", "HP Inc.", nil, []string{"hp-printers"}},
		"issuer of another role": {"server", "HP Inc.", nil, nil},
		"brand name":             {"printer", "", []string{"HPI0123ab.example"}, []string{"hp-printers"}},
		"issuer and name agree":  {"printer", "HP Inc.", []string{"HPI0123ab"}, []string{"hp-printers"}},
		"a brand and one of it": {
			"router", "UniFi", []string{"UDM-Pro.example"}, []string{"ubiquiti", "ubiquiti-udm-pro"},
		},
		"a company suggests later": {"tv_media", "Linkplay", nil, nil},
		"nothing known":            {"printer", "Example CA", []string{"www.example"}, nil},
	} {
		assert.Equal(t, tc.want, r.CertificateProducts(tc.role, tc.issuer, tc.names, ""), name)
	}
	assert.Equal(t, "wiim", r.CorporateProduct("tv_media", []string{"Linkplay"}))
	assert.Empty(t, r.CorporateProduct("printer", []string{"Linkplay"}))
	assert.Empty(t, r.CorporateProduct("tv_media", []string{"Linkplay", "Sound United"}))
}

// A model is one of the brand that a hint can name beside it, or the two would
// contradict each other.
func TestBrandHintsAreFamiliesOfTheirModels(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for match, id := range r.targets {
		brand := r.targets[ModelMatch{DeviceID: match.DeviceID}]
		if match.Model != "" && brand != "" && brand != id {
			assert.Equal(t, brand, r.byID[id].Relations.Parent, id)
		}
	}
}

func TestAdapterProduct(t *testing.T) {
	r, err := LoadDeviceRecognition([]byte(`version: 1
devices:
  - device_id: hp-printers
    brand: HP
    brand_hints: [{product: hp-printers, source: adapter_vendor, device_type: printer, pattern: 'Hewlett Packard'}]
`))
	require.NoError(t, err)
	assert.Equal(t, "hp-printers", r.AdapterProduct("printer", " hewlett packard "))
	assert.Empty(t, r.AdapterProduct("server", "Hewlett Packard"))
	assert.Empty(t, r.AdapterProduct("printer", "Hewlett Packard Enterprise"))
	assert.Empty(t, r.AdapterProduct("printer", ""))
	paths := r.RecognitionPaths("hp-printers")
	require.Len(t, paths, 1)
	assert.Equal(t, "adapter_vendor", paths[0].Source)
	assert.True(t, paths[0].SuggestionOnly)
	require.Len(t, paths[0].Conditions, 2)
	assert.Contains(t, paths[0].Conditions[0].Values[0], "Hewlett Packard")
	assert.Equal(t, []string{"printer"}, paths[0].Conditions[1].Values)

	bundled, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	assert.Empty(t, bundled.AdapterProduct("printer", "Hewlett Packard"))
}

func TestObservedReports(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	item := func(signal, name, version, family string) ObservedItem {
		return ObservedItem{Evidence: Evidence{Signal: signal, Name: name, Version: version}, Family: family}
	}
	type summary struct {
		kind    productcatalog.Kind
		target  Target
		release Release
	}
	for name, tc := range map[string]struct {
		port  int
		items []ObservedItem
		want  []summary
	}{
		"software": {443, []ObservedItem{item("service", "nginx httpd", "1.26.2", "")}, []summary{
			{productcatalog.Software, Target{ProductID: "nginx"}, Release{Version: "1.26.2"}},
		}},
		"unlisted software": {443, []ObservedItem{item("service", "Example Server", "1", "")}, nil},
		"OS": {0, []ObservedItem{item("os", "Ubuntu Linux", "24.04", "linux")}, []summary{
			{productcatalog.OS, Target{ProductID: "ubuntu"}, Release{Family: "Linux", Version: "24.04"}},
		}},
		"unlisted OS": {0, []ObservedItem{item("os", "FreeBSD", "14", "FreeBSD")}, []summary{
			{productcatalog.OS, Target{Label: "FreeBSD"}, Release{Family: "BSD", Version: "14"}},
		}},
		"OS family": {0, []ObservedItem{item("os", "", "", "Linux")}, []summary{
			{productcatalog.OS, Target{}, Release{Family: "Linux"}},
		}},
		"an OS that is no longer recognized": {0, []ObservedItem{item("os", "", "", "")}, []summary{
			{productcatalog.OS, Target{}, Release{}},
		}},
		"a model with its family": {0, []ObservedItem{
			item("hardware", "iPhone", "", ""), item("hardware", "iPhone 15", "", ""),
		}, []summary{{productcatalog.Hardware, Target{ProductID: "apple-iphone-15"}, Release{}}}},
		"unlisted hardware": {0, []ObservedItem{item("hardware", "Example", "", "")}, []summary{
			{productcatalog.Hardware, Target{}, Release{}},
		}},
		"nothing": {0, nil, nil},
	} {
		o := &Observation{
			ID: "o", ObservedAt: at, Source: "inventory-import",
			Subject: Subject{HostID: "h", Scope: "local", Address: "192.0.2.10", Port: tc.port},
		}
		if tc.port != 0 {
			o.State, o.Subject.Transport = "open", "tcp"
		}
		var got []summary
		for _, r := range c.ObservedReports(o, tc.items) {
			assert.Equal(t, "o", r.ID, name)
			assert.Equal(t, "inventory-import", r.Source, name)
			assert.Equal(t, StrengthObserved, r.Strength, name)
			assert.Equal(t, at, r.ObservedAt, name)
			assert.Equal(t, Endpoint{Address: "192.0.2.10", Transport: o.Subject.Transport, Port: tc.port}, r.Endpoint)
			got = append(got, summary{r.Kind, r.Target, r.Release})
		}
		assert.Equal(t, tc.want, got, name)
	}
}

func TestBundledNameConfirmation(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	seen := make(map[string]bool)
	for key, matches := range r.models {
		for _, match := range matches {
			id := r.HardwareID(match)
			p := r.byID[id]
			seen[id] = true
			ambiguous := id == "ubiquiti-usw-flex" || id == "ubiquiti-udm-pro" || id == "wiim-pro"
			assert.Equal(t, !ambiguous, r.CorroboratesName("", key+".example", p.Vendor, id), id)
			for _, suffix := range []string{"-2", " (2)", "2", "-2.5G", "-Mini", "-Plus", "-Pro", "-Max", "-LAB123"} {
				name := key + suffix + ".example"
				assert.False(t, r.CorroboratesName("", name, p.Vendor, id), name)
			}
		}
	}
	assert.Len(t, seen, 19)
}

func TestPlejdGatewayLongerSibling(t *testing.T) {
	for _, sibling := range []struct{ name, model string }{
		{"Plejd Lab", "GWY-01 Plus"},
		{"Plejd Gateway Plus", "LAB-02"},
	} {
		products := maps.Clone(testCatalog(t).byID)
		const id = "plejd-lab"
		products[id] = &productcatalog.Product{
			Kind: productcatalog.Hardware, ID: id, Vendor: "Plejd", Name: sibling.name, Model: sibling.model,
		}
		r, err := loadDeviceRecognition(deviceHintYAML, products)
		require.NoError(t, err)
		product, confirmed := r.ObservedName("Plejd-Gateway.local", "Plejd AB", "", nil)
		assert.Equal(t, "plejd-gateway", product)
		assert.False(t, confirmed, sibling)
	}
}

func TestFamilyNameConfirmation(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct {
		role, name, product string
		confirm             bool
	}{
		{"tv_media", "Denon-AVC-X4800H2", "denon", false},
		{"tv_media", "Marantz-Lab-2", "marantz", false},
		{"phone", "Galaxy-Z-Flip88-Plus", "samsung-galaxy", false},
		{"appliance", "roborock-vacuum-z9876", "roborock", true},
		{"smart_home", "homey-0123456789abcdef01234567", "athom-homey", true},
		{"printer", "HPIABC123", "hp-printers", true},
		{"tv_media", "LG-webOS-TV", "lg-webos-tv", true},
		{"energy", "envoy", "enphase-iq-gateway", true},
	} {
		for _, suffix := range []string{"", "-2", " (2)", "2", "-Mini", "-Plus", "-Max"} {
			name := tc.name + suffix + ".example"
			vendor := r.byID[tc.product].Vendor
			assert.Equal(t, tc.confirm && suffix == "", r.CorroboratesName(tc.role, name, vendor, tc.product), name)
		}
	}
}
