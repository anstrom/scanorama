package dnssd

import (
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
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

func (s *testSocket) SetReadDeadline(deadline time.Time) error {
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
	require.NoError(t, query(socket, types))
	require.Equal(t, []string{"_hap._tcp.local.", "_ipp._tcp.local."}, socket.questions)
	socket.err = net.ErrClosed
	require.ErrorIs(t, query(socket, types), net.ErrClosed)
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
		{netip.MustParseAddr("192.0.2.2"), "_ipp._tcp", 631, ""},
		{netip.MustParseAddr("192.0.2.3"), "_ipp._tcp", 631, ""},
	}, rows)
	socket.err = net.ErrClosed
	_, err = collect(t.Context(), socket, prefix, skip, catalog)
	require.ErrorIs(t, err, net.ErrClosed)
}
