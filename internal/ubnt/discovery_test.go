package ubnt

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	d, ok := DecodeV1(packet, ip)
	require.True(t, ok)
	assert.Equal(t, "02:00:00:00:00:01", d.MAC)
	assert.Equal(t, "Hall", d.Name)
	require.NotNil(t, d.Uptime)
	assert.Equal(t, uint32(258), *d.Uptime)
	assert.Equal(t, "UFP-UAP-B.MT7622_SOC.a620", d.BoardKey())
	d.Firmware = "UDM.MT7622_SOC.v1"
	assert.Empty(t, d.BoardKey())
	d.Platform = "USW"
	assert.False(t, d.APBridge())
	for i := range packet {
		_, ok = DecodeV1(packet[:i], ip)
		require.False(t, ok)
	}
}

func TestRejectMalformedDiscovery(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	for _, p := range [][]byte{
		nil, {1, 0, 0, 0}, {1, 0, 0, 1, 1}, {1, 0, 0, 3, 1, 0, 1}, reply(platform), reply(address),
		reply(address, platform, platform), reply(address, platform, "\x0a\x00"), reply(address, platform, "\x10a"),
		reply(address, platform, "\x0b\x00"), reply(address, platform, "\x0b\xff"), reply(address, platform, "\x02x"),
		reply(address, platform, "\x02\x02\x00\x00\x00\x00\x02\xc0\x00\x02\x01"),
		reply(address, platform, "\x81"+string(make([]byte, MaxPacket))),
	} {
		_, ok := DecodeV1(p, ip)
		assert.False(t, ok)
	}
	p := reply(address, platform)
	_, ok := DecodeV1(p, netip.MustParseAddr("192.0.2.2"))
	assert.False(t, ok)
	p[0] = 2
	_, ok = DecodeV1(p, ip)
	assert.False(t, ok)
}
