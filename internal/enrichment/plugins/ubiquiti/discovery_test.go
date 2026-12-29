package ubiquiti

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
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
	require.Len(t, values, 8)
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

func TestConsoleModel(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	target := probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:10001"), MAC: "02:00:00:00:00:01"}
	target.ConfiguredNetworks = []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	}
	// A public interface, remote access name, IDs, port metadata and a
	// second version have no place in the stored facts or diagnostics.
	packet := reply(address, "\x02\x02\x00\x00\x00\x00\x02\xcb\x00\x71\x05",
		"\x15UDR7", "\x0cUDR7", "\x16test-version", "\x17\x01", "\x2f203.0.113.5",
		"\x30remote.example.test", "\x20device-example", "\x2binstallation-example", "\x33private-example",
		"\x32{\"name\":\"test-port\"}")
	plugin := Plugin()
	values, err := plugin.Decode(t.Context(), target, packet)
	require.NoError(t, err)
	assert.ElementsMatch(t, []probe.Value{
		{Capability: source + ".mac", Text: target.MAC},
		{Capability: source + ".platform", Text: "UDR7"},
		{Capability: source + ".model_code", Text: "UDR7"},
	}, values)
	for i := range packet {
		values, err = plugin.Decode(t.Context(), target, packet[:i])
		require.NoError(t, err)
		require.Empty(t, values)
	}
	for _, fields := range [][]string{
		{address, "\x0cUDR7", "\x15UDMPRO"}, {address, "\x15UDR7", "\x15UDR7"},
		{address, "\x0cUDR7", "\x15"}, {address, "\x0cUDR7", "\x15\xff"},
		{address, "\x15UDR7\n"}, {address, "\x15" + strings.Repeat("X", 65)},
		{address, "\x15203.0.113.5"}, {address, "\x15remote.example.test"},
	} {
		values, err = plugin.Decode(t.Context(), target, reply(fields...))
		require.NoError(t, err)
		assert.Empty(t, values, fields)
	}
	assert.Empty(t, logs.String(), "decoding a reply must not log packet data, even on failure")
}

func TestModelWithoutPlatform(t *testing.T) {
	target := probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:10001")}
	for _, code := range []string{"UDR7", "LAB-X9", strings.Repeat("X", 64)} {
		values, err := Plugin().Decode(t.Context(), target, reply(address, "\x15"+code))
		require.NoError(t, err)
		require.Contains(t, values, probe.Value{Capability: source + ".model_code", Text: code})
		require.Contains(t, values, probe.Value{Capability: source + ".platform", Text: code})
	}
}

func TestFieldLimit(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	fields := []string{address, "\x15UDR7"}
	for len(fields) < maxFields {
		fields = append(fields, "\x32{}")
	}
	_, ok := decodeV1(reply(fields...), ip)
	require.True(t, ok)
	_, ok = decodeV1(reply(append(fields, "\x32{}")...), ip)
	require.False(t, ok)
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

func TestConsoleInterfaces(t *testing.T) {
	const peer = "\x02\x02\x00\x00\x00\x00\x02\xc6\x33\x64\x02"
	target := probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:10001"),
		ConfiguredNetworks: []netip.Prefix{
			netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/28"),
		},
	}
	decodeFields := func(fields ...string) map[netip.Addr]string {
		t.Helper()
		values, err := Plugin().Decode(t.Context(), target, reply(fields...))
		require.NoError(t, err)
		for _, v := range values {
			if v.Capability == source+".mac" {
				return v.Interfaces
			}
		}
		return nil
	}
	want := map[netip.Addr]string{netip.MustParseAddr("198.51.100.2"): "02:00:00:00:00:02"}
	assert.Equal(t, want, decodeFields(peer, address, "\x15UDR7", peer,
		peer[:7]+"\xc6\x33\x64\x12", peer[:7]+"\xcb\x00\x71\x05",
		peer[:7]+"\xc6\x33\x64\x0f", peer[:7]+"\xc6\x33\x64\x00",
		"\x02\x01"+peer[2:7]+"\xc6\x33\x64\x03"))
	assert.Empty(t, decodeFields(peer, "\x15UDR7"))
	assert.Empty(t, decodeFields(address, platform, peer))
	assert.Empty(t, decodeFields(address, "\x15UDR7", peer, address[:7]+peer[7:]))
	assert.Empty(t, decodeFields(address, "\x15UDR7", peer+"x"))
	fields := make([]string, 0, maxInterfaces+2)
	fields = append(fields, address, "\x15UDR7")
	for range maxInterfaces - 1 {
		fields = append(fields, peer)
	}
	assert.Equal(t, want, decodeFields(fields...))
	assert.Empty(t, decodeFields(append(fields, peer)...))
	target.ConfiguredNetworks = target.ConfiguredNetworks[1:]
	assert.Empty(t, decodeFields(address, "\x15UDR7", peer))
}
