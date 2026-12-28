package enrichment

import (
	"context"
	"net"
	"net/netip"
	"time"

	"github.com/anstrom/scanorama/internal/ubnt"
)

// ProbeUbiquiti sends one version 1 discovery request to a scanned host.
// A connected UDP socket accepts datagrams only from the requested endpoint.
func ProbeUbiquiti(ctx context.Context, ip netip.Addr) (ubnt.Device, bool) {
	return probeUbiquiti(ctx, netip.AddrPortFrom(ip, ubnt.Port))
}

func probeUbiquiti(ctx context.Context, target netip.AddrPort) (ubnt.Device, bool) {
	ip := target.Addr()
	if !ip.Is4() || (!ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()) {
		return ubnt.Device{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp4", target.String())
	if err != nil {
		return ubnt.Device{}, false
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err = conn.Write([]byte{1, 0, 0, 0}); err != nil {
		return ubnt.Device{}, false
	}
	var packet [ubnt.MaxPacket + 1]byte
	n, err := conn.Read(packet[:])
	if err != nil {
		return ubnt.Device{}, false
	}
	return ubnt.DecodeV1(packet[:n], ip)
}
