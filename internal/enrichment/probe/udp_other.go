//go:build !unix

package probe

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// Fail closed on platforms without a reviewed socket broadcast guard.
func dialUDP(context.Context, netip.AddrPort) (net.Conn, error) {
	return nil, errors.ErrUnsupported
}
