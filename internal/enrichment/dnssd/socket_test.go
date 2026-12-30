package dnssd

import (
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productrules"
)

func TestLinkSelection(t *testing.T) {
	prefix := netip.MustParsePrefix("192.0.2.128/25")
	const flags = net.FlagUp | net.FlagMulticast
	interfaces := []net.Interface{{Index: 1, Flags: net.FlagUp}, {Index: 2, Flags: flags}, {Index: 3, Flags: flags}}
	addresses := func(i *net.Interface) ([]net.Addr, error) {
		require.NotEqual(t, 1, i.Index)
		return []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.5"), Mask: net.CIDRMask(24, 32)}}, nil
	}
	iface, ip, err := selectLink(prefix, interfaces[:2], addresses)
	require.NoError(t, err)
	require.Equal(t, 2, iface.Index)
	require.Equal(t, "192.0.2.5", ip.String())
	_, _, err = selectLink(prefix, interfaces, addresses)
	require.ErrorContains(t, err, "multiple interfaces")
	_, _, err = selectLink(netip.MustParsePrefix("192.0.2.0/23"), interfaces, addresses)
	require.ErrorContains(t, err, "not on a directly connected")
}

func TestBrowseInvalidOrCanceled(t *testing.T) {
	for _, cidr := range []string{"bad", "2001:db8::/64"} {
		_, err := Browse(t.Context(), cidr, nil)
		require.ErrorContains(t, err, "IPv4 CIDR")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Browse(ctx, "192.0.2.0/24", nil)
	require.ErrorIs(t, err, context.Canceled)
}

type packet struct {
	peer netip.AddrPort
	wire []byte
}

type testSocket struct {
	t         *testing.T
	questions []string
	packets   []packet
	err       error
}

func (s *testSocket) WriteToUDP(b []byte, group *net.UDPAddr) (int, error) {
	require.Equal(s.t, "224.0.0.251:5353", group.String())
	var msg dns.Msg
	require.NoError(s.t, msg.Unpack(b))
	require.False(s.t, msg.RecursionDesired)
	require.Len(s.t, msg.Question, 1)
	require.Equal(s.t, dns.TypePTR, msg.Question[0].Qtype)
	s.questions = append(s.questions, msg.Question[0].Name)
	return len(b), s.err
}

func (s *testSocket) SetDeadline(deadline time.Time) error {
	require.WithinDuration(s.t, time.Now().Add(browseWindow), deadline, time.Second)
	return nil
}

func (s *testSocket) ReadFromUDPAddrPort(buf []byte) (int, netip.AddrPort, error) {
	if len(s.packets) == 0 {
		return 0, netip.AddrPort{}, s.err
	}
	p := s.packets[0]
	s.packets = s.packets[1:]
	return copy(buf, p.wire), p.peer, nil
}

func TestCatalogQueries(t *testing.T) {
	socket := &testSocket{t: t}
	types := map[string]productrules.Weights{"_ipp._tcp": {}, "_hap._tcp": {}}
	require.NoError(t, query(t.Context(), socket, types))
	require.Equal(t, []string{"_hap._tcp.local.", "_ipp._tcp.local.", "_services._dns-sd._udp.local."},
		socket.questions)
	socket.err = net.ErrClosed
	require.ErrorIs(t, query(t.Context(), socket, types), net.ErrClosed)
}

func TestCollectFiltersAndOrdersResponses(t *testing.T) {
	prefix := netip.MustParsePrefix("192.0.2.0/24")
	skip := func(ip net.IP) bool { return ip.Equal(net.ParseIP("192.0.2.8")) }
	reply := func(addr string) packet {
		peer := netip.MustParseAddrPort(addr)
		msg := dns.Msg{MsgHdr: dns.MsgHdr{Response: true}}
		for _, record := range []string{
			"_ipp._tcp.local. 10 IN PTR Printer._ipp._tcp.local.",
			"Printer._ipp._tcp.local. 10 IN SRV 0 0 631 box.local.",
			"box.local. 10 IN A " + peer.Addr().String(),
		} {
			r, err := dns.NewRR(record)
			require.NoError(t, err)
			msg.Answer = append(msg.Answer, r)
		}
		wire, err := msg.Pack()
		require.NoError(t, err)
		return packet{peer, wire}
	}
	socket := &testSocket{t: t, err: os.ErrDeadlineExceeded, packets: []packet{
		reply("192.0.2.8:5353"), reply("192.0.2.4:53"), reply("198.51.100.1:5353"),
		{netip.MustParseAddrPort("192.0.2.1:5353"), []byte{1}},
		reply("192.0.2.3:5353"), reply("192.0.2.2:5353"), reply("192.0.2.3:5353"),
	}}
	catalog := productrules.Builtin()
	rows, err := collect(t.Context(), socket, prefix, skip, catalog)
	require.NoError(t, err)
	require.Equal(t, []Service{
		{Address: netip.MustParseAddr("192.0.2.2"), Type: "_ipp._tcp", Port: 631},
		{Address: netip.MustParseAddr("192.0.2.3"), Type: "_ipp._tcp", Port: 631},
	}, rows)
	socket.err = net.ErrClosed
	_, err = collect(t.Context(), socket, prefix, skip, catalog)
	require.ErrorIs(t, err, net.ErrClosed)
}

// The fake answers every question on the same socket, then times out.
// The deadline must cover every write and read, even with a shorter parent.
type responder struct {
	testSocket
	deadline time.Time
	sent     []time.Time
}

func (r *responder) SetDeadline(deadline time.Time) error {
	require.Empty(r.t, r.questions)
	require.True(r.t, r.deadline.IsZero())
	r.deadline = deadline
	return nil
}

func (r *responder) WriteToUDP(b []byte, group *net.UDPAddr) (int, error) {
	require.True(r.t, time.Now().Before(r.deadline))
	r.sent = append(r.sent, time.Now())
	n, err := r.testSocket.WriteToUDP(b, group)
	require.NoError(r.t, err)
	name := r.questions[len(r.questions)-1]
	records := []string{name + " 60 IN PTR Room." + name, "Room." + name + " 60 IN SRV 0 0 1234 box.local.",
		"box.local. 60 IN A 127.0.0.1"}
	if name == "_services._dns-sd._udp.local." {
		records = []string{name + " 60 IN PTR _sample._tcp.local."}
	}
	msg := dns.Msg{MsgHdr: dns.MsgHdr{Response: true}}
	for _, record := range records {
		rr, parseErr := dns.NewRR(record)
		require.NoError(r.t, parseErr)
		msg.Answer = append(msg.Answer, rr)
	}
	wire, err := msg.Pack()
	require.NoError(r.t, err)
	r.packets = append(r.packets, packet{netip.MustParseAddrPort("127.0.0.1:5353"), wire})
	return n, nil
}

func (r *responder) ReadFromUDPAddrPort(buf []byte) (int, netip.AddrPort, error) {
	if len(r.packets) == 0 {
		return 0, netip.AddrPort{}, os.ErrDeadlineExceeded
	}
	return r.testSocket.ReadFromUDPAddrPort(buf)
}

func TestBrowseSharedDeadline(t *testing.T) {
	catalog := productrules.Builtin()
	for _, budget := range []time.Duration{time.Second, 30 * time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		t.Cleanup(cancel)
		socket := &responder{testSocket: testSocket{t: t}}
		prefix := netip.MustParsePrefix("127.0.0.0/8")
		start := time.Now()
		rows, err := exchange(ctx, socket, prefix, func(net.IP) bool { return false }, catalog)
		require.NoError(t, err)
		require.Len(t, rows, len(catalog.MDNS)+1)
		require.Len(t, socket.questions, len(rows))
		require.Contains(t, rows, Service{Address: netip.MustParseAddr("127.0.0.1"), Type: "_sample._tcp"})
		require.True(t, time.Now().Before(socket.deadline))
		parent, _ := ctx.Deadline()
		require.False(t, socket.deadline.After(parent))
		require.LessOrEqual(t, socket.deadline.Sub(start), 4*time.Second+10*time.Millisecond)
	}
}

func TestBrowsePacesQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		socket := &responder{testSocket: testSocket{t: t}}
		prefix := netip.MustParsePrefix("127.0.0.0/8")
		catalog := productrules.Builtin()
		rows, err := exchange(t.Context(), socket, prefix, func(net.IP) bool { return false }, catalog)
		require.NoError(t, err)
		require.Len(t, rows, len(catalog.MDNS)+1)
		for i := 1; i < len(socket.sent); i++ {
			require.GreaterOrEqual(t, socket.sent[i].Sub(socket.sent[i-1]), time.Millisecond)
		}
		require.Greater(t, socket.deadline.Sub(socket.sent[len(socket.sent)-1]), 3500*time.Millisecond)
	})
}
