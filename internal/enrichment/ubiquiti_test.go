package enrichment

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUbiquitiUnicast(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
	got := make(chan string, 1)
	go func() {
		var b [64]byte
		n, src, _ := conn.ReadFromUDP(b[:])
		got <- string(b[:n])
		_, _ = conn.WriteToUDP([]byte("\x01\x00\x00\x13\x02\x00\x0a\x02\x00\x00\x00\x00\x01"+
			"\x7f\x00\x00\x01\x0c\x00\x03USW"), src)
	}()
	d, ok := probeUbiquiti(t.Context(), conn.LocalAddr().(*net.UDPAddr).AddrPort())
	require.True(t, ok)
	assert.Equal(t, "\x01\x00\x00\x00", <-got)
	assert.Equal(t, "USW", d.Platform)
	assert.False(t, d.APBridge())
	for _, ip := range []string{"255.255.255.255", "224.0.0.1", "::1", "0.0.0.0"} {
		_, ok = ProbeUbiquiti(t.Context(), netip.MustParseAddr(ip))
		assert.False(t, ok)
	}
}
