//go:build unix

package probe

import (
	"context"
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

func dialUDP(ctx context.Context, endpoint netip.AddrPort) (net.Conn, error) {
	// Go enables broadcast on UDP sockets. Clear it before connect so the
	// kernel rejects broadcasts even if the scan supplied no prefix.
	dialer := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
		var sockErr error
		err := raw.Control(func(fd uintptr) {
			sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST, 0)
		})
		if err != nil {
			return err
		}
		return sockErr
	}}
	return dialer.DialContext(ctx, "udp4", endpoint.String())
}
