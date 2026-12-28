package dnssd

import (
	"net/netip"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productrules"
)

func TestResponses(t *testing.T) {
	catalog := productrules.Builtin()
	peer := netip.MustParseAddr("192.0.2.2")
	other := netip.MustParseAddr("192.0.2.3")
	rr := func(s string) dns.RR {
		r, err := dns.NewRR(s)
		require.NoError(t, err)
		return r
	}
	ptr := rr("_AirPlay._tcp.local. 30 IN PTR Lounge._airplay._tcp.local.")
	srv := rr("lounge._airplay._tcp.local. 30 IN SRV 0 0 7000 box.local.")
	txt := rr(`lounge._airplay._tcp.local. 30 IN TXT "name=Lounge" "MODEL=AppleTV6,2"`)
	addr := rr("Box.local. 30 IN A 192.0.2.2")
	a := responses{}
	a.add(peer, &dns.Msg{Answer: []dns.RR{ptr}, Extra: []dns.RR{srv, txt}})
	a.add(other, &dns.Msg{Answer: []dns.RR{addr}})
	require.Empty(t, a.services(catalog), "do not join records across hosts")
	a.add(peer, &dns.Msg{Answer: []dns.RR{addr, ptr}})
	require.Equal(t, []Service{{peer, "_airplay._tcp", 7000, "AppleTV6,2"}}, a.services(catalog))
	a.add(peer, &dns.Msg{Answer: []dns.RR{rr("lounge._airplay._tcp.local. 0 IN TXT model=gone")}})
	require.Empty(t, a.services(catalog)[0].Model)
	a.add(peer, &dns.Msg{Answer: []dns.RR{rr("Box.local. 0 IN A 192.0.2.2")}})
	require.Empty(t, a.services(catalog))
}

func TestModelKeys(t *testing.T) {
	keys := productrules.Builtin().MDNSModelKeys
	require.Equal(t, "Printer", model(keys["_ipp._tcp"], []string{"product=Fallback", "ty=Printer"}))
	require.Empty(t, model(keys["_raop._tcp"], []string{"model=wrong", "am=bad\x1b[1m", "name=Personal"}))
	require.Equal(t, "Receiver", model(keys["_raop._tcp"], []string{"am=Receiver"}))
}
