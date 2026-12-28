// Package dnssd browses catalog services on a directly attached IPv4 link.
package dnssd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"

	"github.com/anstrom/scanorama/internal/productrules"
)

// Service is a resolved advertisement, not a hardware identification.
type Service struct {
	Address netip.Addr
	Type    string
	Port    uint16
	Model   string
}

func link(prefix netip.Prefix) (*net.Interface, netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, netip.Addr{}, err
	}
	return selectLink(prefix, interfaces, (*net.Interface).Addrs)
}

func selectLink(prefix netip.Prefix, interfaces []net.Interface,
	addresses func(*net.Interface) ([]net.Addr, error)) (*net.Interface, netip.Addr, error) {
	var chosen *net.Interface
	var source netip.Addr
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := addresses(&iface)
		if err != nil {
			return nil, netip.Addr{}, err
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || !p.Contains(prefix.Addr()) || p.Bits() > prefix.Bits() {
				continue
			}
			if chosen != nil && chosen.Index != iface.Index {
				return nil, source, fmt.Errorf("multiple interfaces for %s", prefix)
			}
			chosen, source = &iface, p.Addr()
		}
	}
	if chosen == nil {
		return nil, source, fmt.Errorf("%s is not on a directly connected multicast interface", prefix)
	}
	return chosen, source, nil
}

// Browse uses an ephemeral port for legacy unicast replies. No system mDNS
// daemon, privileged socket or reverse-name response is needed.
func Browse(ctx context.Context, cidr string, excluded func(net.IP) bool) ([]Service, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() {
		return nil, fmt.Errorf("expected IPv4 CIDR, got %q", cidr)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	iface, source, err := link(prefix.Masked())
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: source.AsSlice()})
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	socket := ipv4.NewPacketConn(conn)
	if err := socket.SetMulticastInterface(iface); err != nil {
		return nil, err
	}
	if err := socket.SetMulticastTTL(multicastTTL); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	catalog := productrules.Builtin()
	if err := query(conn, catalog.MDNS); err != nil {
		return nil, err
	}
	return collect(ctx, conn, prefix, excluded, catalog)
}

const (
	multicastTTL  = 255
	packetSize    = 9000
	browseWindow  = 4 * time.Second
	maxPackets    = 1024
	maxModelBytes = 128
)

type packetSocket interface {
	WriteToUDP([]byte, *net.UDPAddr) (int, error)
	SetReadDeadline(time.Time) error
	ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
}

func query(conn packetSocket, types map[string]productrules.Weights) error {
	group := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	for _, service := range slices.Sorted(maps.Keys(types)) {
		q := new(dns.Msg).SetQuestion(service+".local.", dns.TypePTR)
		q.RecursionDesired = false
		b, err := q.Pack()
		if err != nil {
			return err
		}
		if _, err := conn.WriteToUDP(b, group); err != nil {
			return err
		}
	}
	return nil
}

func collect(ctx context.Context, conn packetSocket, prefix netip.Prefix, excluded func(net.IP) bool,
	catalog productrules.Catalog) ([]Service, error) {
	if err := conn.SetReadDeadline(time.Now().Add(browseWindow)); err != nil {
		return nil, err
	}
	answers := responses{}
	buf := make([]byte, packetSize)
	for range maxPackets {
		n, peer, err := conn.ReadFromUDPAddrPort(buf)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
		if err != nil {
			return nil, err
		}
		if peer.Port() != 5353 || !prefix.Contains(peer.Addr()) || excluded(peer.Addr().AsSlice()) {
			continue
		}
		var msg dns.Msg
		if msg.Unpack(buf[:n]) != nil || !msg.Response || msg.Rcode != dns.RcodeSuccess {
			continue
		}
		answers.add(peer.Addr(), &msg)
	}
	return answers.services(catalog), nil
}

// A responder may split its DNS-SD records across packets. Never combine
// records from different addresses or different browse windows.
type responses map[netip.Addr][]dns.RR

func (a responses) add(peer netip.Addr, msg *dns.Msg) {
	const maxRecordsPerPeer = 512
	if len(a[peer])+len(msg.Answer)+len(msg.Extra) > maxRecordsPerPeer {
		return
	}
	a[peer] = append(a[peer], msg.Answer...)
	a[peer] = append(a[peer], msg.Extra...)
}

func (a responses) services(catalog productrules.Catalog) []Service {
	seen := map[Service]bool{}
	for peer, records := range a {
		for _, s := range resolve(records, peer, catalog) {
			seen[s] = true
		}
	}
	rows := slices.Collect(maps.Keys(seen))
	slices.SortFunc(rows, compare)
	return rows
}

func compare(a, b Service) int {
	return cmp.Or(a.Address.Compare(b.Address), strings.Compare(a.Type, b.Type),
		cmp.Compare(a.Port, b.Port), strings.Compare(a.Model, b.Model))
}

// Require the whole chain in the responder's answer. Never use an instance
// label as a model or attach a proxy's records to the proxy itself.
func resolve(records []dns.RR, peer netip.Addr, catalog productrules.Catalog) []Service {
	instances := map[string]string{}
	targets := map[string]*dns.SRV{}
	addresses := map[string]bool{}
	txt := map[string][]string{}
	for _, rr := range records {
		h := rr.Header()
		if h.Class&0x7fff != dns.ClassINET {
			continue
		}
		owner := strings.ToLower(h.Name)
		switch r := rr.(type) {
		case *dns.PTR:
			service := strings.TrimSuffix(owner, ".local.")
			instance := strings.ToLower(r.Ptr)
			if _, ok := catalog.MDNS[service]; ok && matches(instance, owner, service) {
				if h.Ttl == 0 {
					delete(instances, instance)
				} else {
					instances[instance] = service
				}
			}
		case *dns.SRV:
			targets[owner] = r
		case *dns.A:
			if r.A.Equal(peer.AsSlice()) {
				addresses[owner] = h.Ttl > 0
			}
		case *dns.TXT:
			if h.Ttl == 0 {
				delete(txt, owner)
			} else {
				txt[owner] = r.Txt
			}
		}
	}
	return endpoints(peer, catalog, instances, targets, addresses, txt)
}

func endpoints(peer netip.Addr, catalog productrules.Catalog, instances map[string]string, targets map[string]*dns.SRV,
	addresses map[string]bool, txt map[string][]string) []Service {
	var rows []Service
	for instance, service := range instances {
		srv := targets[instance]
		if srv == nil || srv.Hdr.Ttl == 0 || srv.Port == 0 || !addresses[strings.ToLower(srv.Target)] {
			continue
		}
		rows = append(rows, Service{peer, service, srv.Port, model(catalog.MDNSModelKeys[service], txt[instance])})
	}
	return rows
}

// Only interpret model keys within their service. TXT can include tokens,
// personal names and unrelated keys with the same spelling.
func model(keys, fields []string) string {
	for _, key := range keys {
		for _, field := range fields {
			k, v, ok := strings.Cut(field, "=")
			v = strings.TrimSpace(v)
			if ok && strings.EqualFold(k, key) && v != "" && len(v) <= maxModelBytes &&
				strings.IndexFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
				return v
			}
		}
	}
	return ""
}

func matches(instance, owner, service string) bool {
	return owner == service+".local." && strings.HasSuffix(instance, "."+owner)
}
