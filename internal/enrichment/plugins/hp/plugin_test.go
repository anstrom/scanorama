package hp

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestPrinterTrigger(t *testing.T) {
	p := Plugin()
	require.EqualValues(t, 631, p.IPPPort)
	for _, tc := range []struct {
		e    probe.Evidence
		want bool
	}{
		{probe.Evidence{}, false},
		{probe.Evidence{Vendor: "HP Inc."}, false},
		{probe.Evidence{Vendor: "HP Inc.", State: probe.Open}, false},
		{probe.Evidence{Vendor: "HP", Role: "printer"}, true},
		{probe.Evidence{Vendor: "HP", Names: []string{"HPIABC123.local"}}, true},
		{probe.Evidence{Vendor: "HP", Names: []string{"queue.HPIABC123.local"}}, false},
		{probe.Evidence{Vendor: "HP", Role: "server", Services: []string{"_ipp._tcp"}}, false},
		{probe.Evidence{Vendor: "HP", Role: "workstation", Services: []string{"_ipp._tcp"}}, false},
		{probe.Evidence{Vendor: "HP", Role: "server", Banners: []string{"HP Printer"}}, false},
		{probe.Evidence{Vendor: "HP", Services: []string{"_ipps._tcp"}}, false},
		{probe.Evidence{Vendor: "HP", Services: []string{"_pdl-datastream._tcp"}}, true},
		{probe.Evidence{Vendor: "HP Inc.", Role: "printer", ModelAnswered: true}, false},
		{probe.Evidence{Vendor: "Hewlett-Packard", Services: []string{"_ipp._tcp"}}, false},
		{probe.Evidence{Vendor: "HP", Ports: []probe.Endpoint{{Protocol: "tcp", Port: 9100}}}, true},
		{probe.Evidence{Vendor: "HP", Ports: []probe.Endpoint{{Protocol: "udp", Port: 631}}}, false},
		{probe.Evidence{State: probe.Open}, false},
		{probe.Evidence{State: probe.Open, Banners: []string{"HP LaserJet Example"}}, true},
		{probe.Evidence{State: probe.Open, Vendor: "Example", Banners: []string{"HP LaserJet Example"}}, false},
		{probe.Evidence{Vendor: "Hewlett Packard Enterprise", State: probe.Open}, false},
	} {
		tc.e.State = probe.Open
		assert.Equal(t, tc.want, p.Trigger(tc.e), "%+v", tc.e)
	}
}

const (
	testModel    = "HP Example 42"
	modelName    = "printer-make-and-model"
	firmwareName = "printer-firmware-string-version"
)

func field(value string) string {
	return string(binary.BigEndian.AppendUint16(nil, uint16(len(value)))) + value
}

func text(name, value string) string { return "\x41" + field(name) + field(value) }

func reply(data string) string {
	return "\x01\x01\x00\x00\x00\x00\x00\x01\x01" +
		"\x47" + field("attributes-charset") + field("utf-8") +
		"\x48" + field("attributes-natural-language") + field("en") + "\x04" + data + "\x03"
}

func TestPrinterAttributes(t *testing.T) {
	p := Plugin()
	data := reply(text(modelName, testModel) + text(firmwareName, "EX.1.2") + text("", "2.1") +
		text("printer-serial-number", "private") + text("job-name", "private") +
		text("printer-impressions-completed", "1234"))
	values, err := p.Decode(t.Context(), probe.Target{}, []byte(data))
	require.NoError(t, err)
	assert.Equal(t, []probe.Value{
		{Capability: "hp.printer.model", Text: testModel},
		{Capability: "hp.printer.firmware", Text: "EX.1.2, 2.1"},
	}, values)
	localized := reply("\x35" + field(modelName) + field(field("en")+field(testModel)))
	values, err = p.Decode(t.Context(), probe.Target{}, []byte(localized))
	require.NoError(t, err)
	assert.Equal(t, []probe.Value{{Capability: "hp.printer.model", Text: testModel}}, values)
}

func TestRejectPrinterReply(t *testing.T) {
	p := Plugin()
	model := text(modelName, testModel)
	good := reply(model)
	for _, data := range []string{
		"", "\x01\x01\x00\x00\x00\x00\x00\x01\x01\x04" + model + "\x03", good[:len(good)-1], good + "junk",
		good[:2] + "\x04" + good[3:], good[:7] + "\x02" + good[8:],
		reply(model + model), reply(model + "\x41\xff\xff"), reply(text(modelName, "Example Printer")),
		reply(text(modelName, "HP Example SN 123456")), reply(text(modelName, "HP Example\x00")),
		reply(text(firmwareName, "EX.1.2")), reply("\x35" + field(modelName) + field("bad")),
		reply("\x02" + model), reply("\x42" + field(modelName) + field(testModel)),
	} {
		values, err := p.Decode(t.Context(), probe.Target{}, []byte(data))
		require.NoError(t, err)
		assert.Empty(t, values, "%q", data)
	}
}

func TestPrinterBanners(t *testing.T) {
	for _, name := range []string{"Color LaserJet", "ENVY", "Smart Tank", "Photosmart", "DesignJet",
		"PageWide", "LaserJet Pro", "LaserJetMFP", "Officejet"} {
		e := probe.Evidence{State: probe.Open, Banners: []string{"HP " + name + " Example"}}
		assert.True(t, Plugin().Trigger(e), name)
	}
}

func TestOddFirmwarePreservesModel(t *testing.T) {
	for _, fw := range []string{text(firmwareName, "EX 42"), "\x13" + field(firmwareName) + field(""),
		"\x12" + field(firmwareName) + field(""), text(firmwareName, strings.Repeat("x", 100)),
		text(firmwareName, "1") + strings.Repeat(text("", "2"), 16)} {
		values, err := Plugin().Decode(t.Context(), probe.Target{}, []byte(reply(fw+text(modelName, testModel))))
		require.NoError(t, err)
		assert.Equal(t, []probe.Value{{Capability: "hp.printer.model", Text: testModel}}, values)
	}
}

func TestSharedPrinter(t *testing.T) {
	e := probe.Evidence{State: probe.Open, Vendor: "HP", Services: []string{"_ipp._tcp"},
		Banners: []string{"HP Color LaserJet Example"}, Ports: []probe.Endpoint{{Protocol: "tcp", Port: 9100}}}
	for _, role := range []string{"server", "laptop", "hypervisor", "nas", "workstation", "virtual_machine"} {
		e.Role = role
		assert.False(t, Plugin().Trigger(e), role)
	}
	e.Vendor = "Example"
	e.Role = "unknown"
	assert.True(t, Plugin().Trigger(e), "HP banner with direct print port")
	e.Ports = nil
	assert.False(t, Plugin().Trigger(e), "shared queue")
	e.Role = "printer"
	assert.True(t, Plugin().Trigger(e), "HP banner on printer with third-party adapter")
}
