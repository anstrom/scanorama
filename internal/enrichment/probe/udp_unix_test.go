//go:build unix

package probe

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestUnicastIPv4(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "0.1.2.3", "224.0.0.1", "239.255.255.250", "240.1.2.3",
		"255.255.255.255", "::1", "::ffff:192.0.2.1"} {
		assert.False(t, unicastIPv4(netip.MustParseAddr(ip), nil), ip)
	}
	assert.False(t, unicastIPv4(netip.Addr{}, nil))
	for _, tt := range []struct {
		ip, prefix string
		allowed    bool
	}{
		{"192.0.2.0", "192.0.2.1/24", false},
		{"192.0.2.255", "192.0.2.1/24", false},
		{"192.0.2.127", "192.0.2.0/25", false},
		{"192.0.2.255", "192.0.2.0/23", true},
		{"192.0.2.254", "192.0.2.254/31", true},
		{"192.0.2.255", "192.0.2.254/31", true},
		{"192.0.2.255", "192.0.2.255/32", true},
		{"127.0.0.1", "127.0.0.0/8", true},
	} {
		prefixes := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix(tt.prefix)}
		assert.Equal(t, tt.allowed, unicastIPv4(netip.MustParseAddr(tt.ip), prefixes), tt)
	}
}

func udpLoopback(t *testing.T) (*net.UDPConn, netip.AddrPort) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
	return conn, conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func TestUDPBroadcastDisabled(t *testing.T) {
	_, target := udpLoopback(t)
	conn, err := dialUDP(t.Context(), target)
	require.NoError(t, err)
	defer conn.Close()
	raw, err := conn.(*net.UDPConn).SyscallConn()
	require.NoError(t, err)
	var option int
	var sockErr error
	require.NoError(t, raw.Control(func(fd uintptr) {
		option, sockErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST)
	}))
	require.NoError(t, sockErr)
	assert.Zero(t, option)
}

func TestUDPExchange(t *testing.T) {
	for _, size := range []int{0, maxDatagram, maxDatagram + 32} {
		server, target := udpLoopback(t)
		other, _ := udpLoopback(t)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		request := bytes.Repeat([]byte{1}, maxDatagram)
		type result struct {
			data []byte
			err  error
		}
		done := make(chan result, 1)
		go func() {
			data, err := exchangeUDP(ctx, target, request)
			done <- result{data, err}
		}()
		buf := make([]byte, maxDatagram+1)
		n, peer, err := server.ReadFromUDP(buf)
		require.NoError(t, err)
		require.Equal(t, request, buf[:n])
		// Only packets from the requested IP and port may be delivered.
		_, err = other.WriteToUDP([]byte("wrong source"), peer)
		require.NoError(t, err)
		response := bytes.Repeat([]byte{2}, size)
		_, err = server.WriteToUDP(response, peer)
		require.NoError(t, err)
		got := <-done
		cancel()
		if size == maxDatagram {
			require.NoError(t, got.err)
			assert.Equal(t, response, got.data)
		} else {
			require.ErrorContains(t, got.err, "response size")
			assert.Nil(t, got.data)
		}
	}
}

func TestUDPRejectsInvalidRequests(t *testing.T) {
	_, target := udpLoopback(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := exchangeUDP(ctx, netip.AddrPort{}, []byte{1})
	require.ErrorContains(t, err, "destination")
	_, err = exchangeUDP(ctx, target, nil)
	require.ErrorContains(t, err, "request size")
	_, err = exchangeUDP(ctx, target, make([]byte, maxDatagram+1))
	require.ErrorContains(t, err, "request size")
	_, err = exchangeUDP(t.Context(), target, []byte{1})
	require.ErrorContains(t, err, "deadline")
	cancel()
	_, err = exchangeUDP(ctx, target, []byte{1})
	require.ErrorIs(t, err, context.Canceled)
}

func TestUDPReadCancellation(t *testing.T) {
	server, target := udpLoopback(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := exchangeUDP(ctx, target, []byte{1})
		done <- err
	}()
	_, _, err := server.ReadFromUDP(make([]byte, 1))
	require.NoError(t, err)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("UDP read still waiting after cancellation")
	}
}

func TestUDPReadTimeout(t *testing.T) {
	_, target := udpLoopback(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := exchangeUDP(ctx, target, []byte{1})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
