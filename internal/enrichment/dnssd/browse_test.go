package dnssd

import (
	"fmt"
	"net/netip"
	"strings"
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
	txt := rr(`lounge._airplay._tcp.local. 30 IN TXT "name=Lounge" "MODEL=AppleTV6,2" "osvers=18.2"`)
	addr := rr("Box.local. 30 IN A 192.0.2.2")
	a := responses{}
	a.add(catalog, peer, &dns.Msg{Answer: []dns.RR{ptr}, Extra: []dns.RR{srv, txt}})
	a.add(catalog, other, &dns.Msg{Answer: []dns.RR{addr}})
	require.Empty(t, a.services(catalog), "do not join records across hosts")
	a.add(catalog, peer, &dns.Msg{Answer: []dns.RR{addr, ptr}})
	require.Equal(t, []Service{{peer, "_airplay._tcp", 7000, "AppleTV6,2", "18.2"}}, a.services(catalog))
	a.add(catalog, peer, &dns.Msg{Answer: []dns.RR{rr("lounge._airplay._tcp.local. 0 IN TXT model=gone")}})
	require.Empty(t, a.services(catalog)[0].Model)
	a.add(catalog, peer, &dns.Msg{Answer: []dns.RR{rr("Box.local. 0 IN A 192.0.2.2")}})
	require.Empty(t, a.services(catalog))
}

func TestModelKeys(t *testing.T) {
	keys := productrules.Builtin().MDNSModelKeys
	require.Equal(t, "Printer", model(keys["_ipp._tcp"], []string{"product=Fallback", "ty=Printer "}))
	require.Empty(t, model(keys["_raop._tcp"], []string{"model=wrong", "am=bad\x1b[1m", "name=Personal"}))
	require.Equal(t, "Receiver", model(keys["_raop._tcp"], []string{"am=Receiver"}))
	for _, value := range []string{" Model", "Model "} {
		require.Equal(t, "Model", model(keys["_plejd._tcp"], []string{"model=" + value}))
	}
	for _, value := range []string{"invalid\xff", strings.Repeat("M", maxModelBytes+1)} {
		require.Empty(t, model(keys["_plejd._tcp"], []string{"model=" + value}))
	}
}

func TestUnrecognizedTypes(t *testing.T) {
	peer := netip.MustParseAddr("192.0.2.4")
	catalog := productrules.Builtin()
	answers := responses{}
	add := func(name string, ttl uint32) {
		ptr := &dns.PTR{Hdr: dns.RR_Header{Name: "_Services._dns-sd._udp.local.", Class: dns.ClassINET, Ttl: ttl},
			Ptr: name}
		answers.add(catalog, peer, &dns.Msg{Answer: []dns.RR{ptr}})
	}
	for _, name := range []string{"_Lab._udp.local.", "_lab._udp.local.", "_ipp._tcp.local.",
		"_retired._tcp.local.", "_offsite._tcp.example.", "_x._udp.", "thing._x._tcp.local.",
		"_bad name._udp.local.", "_bad\\032name._udp.local.", "_bad._ftp.local.",
		"_" + strings.Repeat("x", 63) + "._tcp.local."} {
		add(name, 60)
	}
	add("_retired._tcp.local.", 0)
	require.Equal(t, []Service{{Address: peer, Type: "_lab._udp"}}, answers.services(catalog))
	for i := range 40 {
		add(fmt.Sprintf("_lab%d._tcp.local.", i), 60)
	}
	require.Len(t, answers.services(catalog), 16)
}

func TestEndpointPacketAtRecordLimit(t *testing.T) {
	peer := netip.MustParseAddr("127.0.0.1")
	catalog := productrules.Builtin()
	rr := func(line string) dns.RR {
		record, err := dns.NewRR(line)
		require.NoError(t, err)
		return record
	}
	filler := rr("other.local. 60 IN A 127.0.0.2")
	ptr := rr("_airplay._tcp.local. 60 IN PTR Room._airplay._tcp.local.")
	srv := rr("Room._airplay._tcp.local. 60 IN SRV 0 0 7000 box.local.")
	addr := rr("box.local. 60 IN A 127.0.0.1")
	txt := rr(`Room._airplay._tcp.local. 60 IN TXT "model=MacBookPro18,3"`)
	listing := rr("_services._dns-sd._udp.local. 60 IN PTR _lab._tcp.local.")

	for _, tc := range []struct {
		name      string
		prior     int
		enumerate bool
		wantCount int
	}{
		{"fits", 508, false, 512},
		{"overflows", 509, false, 509},
		{"fits with listing", 508, true, 512},
		{"overflows with listing", 509, true, 509},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := responses{}
			for range tc.prior {
				a.add(catalog, peer, &dns.Msg{Answer: []dns.RR{filler}})
			}
			msg := &dns.Msg{Answer: []dns.RR{ptr}, Extra: []dns.RR{srv, addr, txt}}
			var want []Service
			if tc.wantCount > tc.prior {
				want = append(want, Service{peer, "_airplay._tcp", 7000, "MacBookPro18,3", ""})
			}
			if tc.enumerate {
				msg.Extra = append(msg.Extra, listing)
				want = append(want, Service{Address: peer, Type: "_lab._tcp"})
			}
			a.add(catalog, peer, msg)
			require.ElementsMatch(t, want, a.services(catalog))
			require.Len(t, a[peer].records, tc.wantCount)
		})
	}
}

func TestEnumerationCannotDisplaceEndpoint(t *testing.T) {
	peer := netip.MustParseAddr("127.0.0.1")
	catalog := productrules.Builtin()
	printer := new(dns.Msg)
	for _, line := range []string{
		"_ipp._tcp.local. 60 IN PTR Lab._ipp._tcp.local.",
		"Lab._ipp._tcp.local. 60 IN SRV 0 0 631 printer.local.",
		"printer.local. 60 IN A 127.0.0.1",
	} {
		rr, err := dns.NewRR(line)
		require.NoError(t, err)
		printer.Answer = append(printer.Answer, rr)
	}
	list := new(dns.Msg)
	for i := range 128 {
		name := fmt.Sprintf("_lab%d._tcp.local.", i%24)
		list.Answer = append(list.Answer, &dns.PTR{Hdr: dns.RR_Header{
			Name: "_services._dns-sd._udp.local.", Class: dns.ClassINET, Ttl: 60}, Ptr: name})
	}
	for _, first := range []bool{false, true} {
		a := responses{}
		if first {
			a.add(catalog, peer, printer)
		}
		for range 4 {
			a.add(catalog, peer, list)
		}
		if !first {
			a.add(catalog, peer, printer)
		}
		require.Len(t, a[peer].records, 3)
		require.Len(t, a[peer].listed, MaxUnrecognizedTypes)
		rows := a.services(catalog)
		require.Contains(t, rows, Service{Address: peer, Type: "_ipp._tcp", Port: 631})
		require.Len(t, rows, 17)
	}
}

func TestDeviceAdvertisementFields(t *testing.T) {
	catalog := productrules.Builtin()
	for _, tc := range []struct {
		service, wantModel, wantVersion string
		fields                          []string
	}{
		{"_devialet-http._tcp", "Phantom 108 dB", "4.31.5.12345",
			[]string{"firmwareFamily=DOS", "firmwareVersion=4.31.5.12345", "manufacturer=Devialet",
				"model=Phantom 108 dB", "serialNumber=example-serial"}},
		{"_plejd._tcp", "GWY-01", "", []string{"model=GWY-01"}},
		{"_homey._tcp", "", "14.2.3", []string{"id=example-id", "name=example-name", "version=14.2.3"}},
		{"_heos-audio._tcp", "Denon Example", "4.123.456",
			[]string{"did=example-did", "vers=4.123.456", "model=Denon Example", "networkid=example-network"}},
		{"_adx._tcp", "", "", []string{"id=example-id"}},
	} {
		t.Run(tc.service, func(t *testing.T) {
			readRR := func(line string) dns.RR {
				t.Helper()
				rr, err := dns.NewRR(line)
				require.NoError(t, err)
				return rr
			}
			peer := netip.MustParseAddr("192.0.2.5")
			owner := tc.service + ".local."
			instance := "synthetic-instance." + owner
			records := []dns.RR{
				readRR(owner + " 30 IN PTR " + instance),
				readRR(instance + " 30 IN SRV 0 0 7000 box.local."),
				readRR("box.local. 30 IN A 192.0.2.5"),
				&dns.TXT{Hdr: dns.RR_Header{Name: instance, Class: dns.ClassINET, Ttl: 30}, Txt: tc.fields},
			}
			require.Equal(t, []Service{{peer, tc.service, 7000, tc.wantModel, tc.wantVersion}},
				resolve(records, peer, catalog))
		})
	}
}
