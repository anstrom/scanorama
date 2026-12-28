package ubiquiti

import (
	"context"
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/structured"
)

func reply(fields ...string) []byte {
	packet := []byte{1, 0, 0, 0}
	for _, field := range fields {
		packet = append(packet, field[0])
		packet = binary.BigEndian.AppendUint16(packet, uint16(len(field)-1))
		packet = append(packet, field[1:]...)
	}
	binary.BigEndian.PutUint16(packet[2:], uint16(len(packet)-4))
	return packet
}

const (
	address  = "\x02\x02\x00\x00\x00\x00\x01\xc0\x00\x02\x01"
	platform = "\x0cUFP-UAP-B"
)

func TestBridge(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	packet := reply("\x01\x02\x00\x00\x00\x00\x02", address,
		"\x02\x02\x00\x00\x00\x00\x02\xc0\x00\x02\x02",
		"\x03UFP-UAP-B.MT7622_SOC.v1.1.0.4.example", "\x0a\x00\x00\x01\x02",
		"\x0bHall", platform, "\x10\xa6\x20", "\x14Unifi-Protect-UAP-Bridge", "\x82\x01\x00")
	plugin := Plugin()
	require.Equal(t, "ubiquiti.discovery", plugin.ID)
	require.EqualValues(t, 10001, plugin.UDPPort)
	require.True(t, plugin.AllowOpenFiltered)
	target := probe.Target{Endpoint: netip.AddrPortFrom(ip, plugin.UDPPort), State: probe.OpenOrFiltered}
	request, err := plugin.Request(t.Context(), target)
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 0, 0, 0}, request)
	values, err := plugin.Decode(t.Context(), target, packet)
	require.NoError(t, err)
	require.Len(t, values, len(plugin.Capabilities))
	facts := make([]capability.StoredFact, 0, len(values))
	for _, v := range values {
		assert.Contains(t, plugin.Capabilities, v.Capability)
		c, reviewed := capability.Lookup(v.Capability)
		require.True(t, reviewed)
		assert.Equal(t, "ubiquiti.discovery.v1", c.ParserRef)
		assert.Empty(t, c.Signal)
		facts = append(facts, capability.StoredFact{Source: v.Capability, ParserRef: c.ParserRef, Value: v.Text})
	}
	got, ok := structured.FromFacts(plugin.ID, facts)
	require.True(t, ok)
	assert.True(t, got.ReportsHardware())
	assert.Equal(t, map[string]string{
		"mac": "02:00:00:00:00:01", "name": "Hall", "platform": "UFP-UAP-B", "chipset": "MT7622_SOC", "board": "a620",
		"component_firmware": "UFP-UAP-B.MT7622_SOC.v1.1.0.4.example", "uptime_seconds": "258",
		"description": "Unifi-Protect-UAP-Bridge",
	}, got.Fields)
	role := devicetype.Classify(devicetype.Signals{Structured: []structured.Reply{got}})
	require.Equal(t, devicetype.AccessPoint, role.Type)
	facts[0].ParserRef = "unreviewed"
	_, ok = structured.FromFacts(plugin.ID, facts)
	require.False(t, ok)
	target.MAC = "02:00:00:00:00:02"
	rejected, err := plugin.Decode(t.Context(), target, packet)
	require.NoError(t, err)
	assert.Empty(t, rejected)
	for i := range packet {
		_, ok = decodeV1(packet[:i], ip)
		require.False(t, ok)
	}
}

func TestRejectMalformedDiscovery(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	for i, p := range [][]byte{
		nil, {1, 0, 0, 0}, {1, 0, 0, 1, 1}, {1, 0, 0, 3, 1, 0, 1}, reply(platform), reply(address),
		reply(address, platform, platform), reply(address, platform, "\x0a\x00"), reply(address, platform, "\x10a"),
		reply(address, platform, "\x0b\x00"), reply(address, platform, "\x0b\xff"), reply(address, platform, "\x02x"),
		reply(address, platform, "\x02\x02\x00\x00\x00\x00\x02\xc0\x00\x02\x01"),
		reply(address, platform, "\x81"+string(make([]byte, maxPacket))),
		reply(address, platform, "\x0b"+strings.Repeat("x", maxText+1)),
		reply(address, "\x0c "),
		reply(platform, "\x02"+strings.Repeat("\x00", macSize)+address[7:]), reply(platform, "\x02\x01"+address[2:]),
	} {
		_, ok := decodeV1(p, ip)
		assert.False(t, ok, "packet %d", i)
	}
	p := reply(address, platform)
	_, ok := decodeV1(p, netip.MustParseAddr("192.0.2.2"))
	assert.False(t, ok)
	p[0] = 2
	_, ok = decodeV1(p, ip)
	assert.False(t, ok)
}

func TestPartialReply(t *testing.T) {
	target := probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:10001"), MAC: "02:00:00:00:00:01"}
	for _, firmware := range []string{"OTHER.MT7622_SOC.v1", "USW", "USW.test", "USW.test.", "USW..v1"} {
		values, err := Plugin().Decode(t.Context(), target,
			reply(address, "\x0cUSW", "\x03"+firmware, "\x0a\x00\x00\x00\x00"))
		require.NoError(t, err)
		assert.ElementsMatch(t, []probe.Value{
			{Capability: source + ".mac", Text: target.MAC},
			{Capability: source + ".platform", Text: "USW"},
			{Capability: source + ".component_firmware", Text: firmware},
			{Capability: source + ".uptime_seconds", Text: "0"},
		}, values)
	}
}

func TestCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	packet, err := Plugin().Request(ctx, probe.Target{})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, packet)
	values, err := Plugin().Decode(ctx, probe.Target{}, nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, values)
}
