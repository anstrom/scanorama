package probe

import (
	"context"
	"errors"
	"net/netip"
)

const maxDatagram = 4096

// unicastIPv4 checks known network boundaries even when the target is routed
// and the kernel cannot recognize the remote subnet's broadcast address.
func unicastIPv4(ip netip.Addr, prefixes []netip.Prefix) bool {
	const (
		multicastStart = 224
		pointToPoint   = 31
	)
	if !ip.Is4() {
		return false
	}
	// Exclude 0/8, multicast, reserved space and the limited broadcast.
	if octet := ip.As4()[0]; octet == 0 || octet >= multicastStart {
		return false
	}
	for _, p := range prefixes {
		if p.Bits() >= pointToPoint || !p.Contains(ip) {
			continue
		}
		if ip == p.Masked().Addr() || !p.Contains(ip.Next()) {
			return false
		}
	}
	return true
}

// exchangeUDP sends one request and accepts one reply from the connected
// endpoint. The runner checks known prefixes and supplies the time budget.
func exchangeUDP(ctx context.Context, endpoint netip.AddrPort, request []byte) ([]byte, error) {
	if endpoint.Port() == 0 || !unicastIPv4(endpoint.Addr(), nil) {
		return nil, errors.New("invalid UDP probe destination")
	}
	if len(request) == 0 || len(request) > maxDatagram {
		return nil, errors.New("invalid UDP probe request size")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("UDP probe requires a deadline")
	}
	conn, err := dialUDP(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	// DialContext only covers dialing. Closing interrupts either I/O operation
	// on cancellation and when the deadline expires.
	closeConn := func() { _ = conn.Close() }
	stop := context.AfterFunc(ctx, closeConn)
	defer func() {
		if stop() {
			closeConn()
		}
	}()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := conn.Write(request); err != nil {
		return nil, err
	}
	// One extra byte distinguishes a full reply from a truncated one.
	reply := make([]byte, maxDatagram+1)
	n, err := conn.Read(reply)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if n == 0 || n > maxDatagram {
		return nil, errors.New("invalid UDP probe response size")
	}
	return reply[:n], nil
}
