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
	"unicode/utf8"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productrules"
)

// Service is a resolved advertisement or, with port zero, an unrecognized
// type listed by this responder. A listing does not establish an endpoint.
type Service struct {
	Address netip.Addr
	Type    string
	Port    uint16
	Model   string
	Version string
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
	return exchange(ctx, conn, prefix, excluded, productrules.Builtin())
}

// All questions share one budget, including writes. A large catalog cannot
// extend the collection window or a caller's shorter deadline.
func exchange(ctx context.Context, conn packetSocket, prefix netip.Prefix, excluded func(net.IP) bool,
	catalog productrules.Catalog) ([]Service, error) {
	deadline := time.Now().Add(browseWindow)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := query(ctx, conn, catalog.MDNS); err != nil {
		return nil, err
	}
	return collect(ctx, conn, prefix, excluded, catalog)
}

const (
	// MaxUnrecognizedTypes limits a responder's enumeration in a report.
	MaxUnrecognizedTypes = 16
	// MaxServices is the import limit across the entire link.
	MaxServices   = 1024
	enumeration   = "_services._dns-sd._udp"
	multicastTTL  = 255
	packetSize    = 9000
	browseWindow  = 4 * time.Second
	maxPackets    = 1024
	maxModelBytes = 128
)

type packetSocket interface {
	WriteToUDP([]byte, *net.UDPAddr) (int, error)
	SetDeadline(time.Time) error
	ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
}

func query(ctx context.Context, conn packetSocket, types map[string]productrules.Weights) error {
	group := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	// Spread 132 questions over about 260 ms, leaving most of the shared
	// window for late answers. UDP queues replies while we send.
	const spacing = 2 * time.Millisecond
	ticker := time.NewTicker(spacing)
	defer ticker.Stop()
	for i, service := range append(slices.Sorted(maps.Keys(types)), enumeration) {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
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
		answers.add(catalog, peer.Addr(), &msg)
	}
	return answers.services(catalog), nil
}

// A responder may split its DNS-SD records across packets. Never combine
// records from different addresses or different browse windows.
type responses map[netip.Addr]*peerAnswers

type peerAnswers struct {
	records []dns.RR
	listed  map[string]bool
}

func (a responses) add(catalog productrules.Catalog, peer netip.Addr, msg *dns.Msg) {
	const maxRecordsPerPeer = 512
	if a[peer] == nil {
		a[peer] = &peerAnswers{listed: make(map[string]bool)}
	}
	reply := a[peer]
	sections := [][]dns.RR{msg.Answer, msg.Extra}
	isEnumeration := func(rr dns.RR) bool {
		return strings.EqualFold(rr.Header().Name, enumeration+".local.")
	}
	count := 0
	for _, section := range sections {
		for _, rr := range section {
			if isEnumeration(rr) {
				reply.list(catalog, rr)
			} else {
				count++
			}
		}
	}
	// Keep endpoint records together. A partial answer can lose the TXT
	// model that distinguishes a laptop from a media receiver.
	if len(reply.records)+count > maxRecordsPerPeer {
		return
	}
	for _, section := range sections {
		for _, rr := range section {
			if !isEnumeration(rr) {
				reply.records = append(reply.records, rr)
			}
		}
	}
}

// A proxy can list services on behalf of other devices. Keep only bounded,
// distinct names, without spending any of the endpoint record budget.
func (r *peerAnswers) list(catalog productrules.Catalog, rr dns.RR) {
	ptr, ok := rr.(*dns.PTR)
	if !ok || ptr.Hdr.Class&0x7fff != dns.ClassINET {
		return
	}
	name, local := strings.CutSuffix(strings.ToLower(ptr.Ptr), ".local.")
	if _, known := catalog.MDNS[name]; !local || known || !productrules.ValidMDNSType(name) {
		return
	}
	if ptr.Hdr.Ttl == 0 {
		delete(r.listed, name)
	} else if len(r.listed) < MaxUnrecognizedTypes {
		r.listed[name] = true
	}
}

func (a responses) services(catalog productrules.Catalog) []Service {
	seen := map[Service]bool{}
	for peer, reply := range a {
		for _, s := range resolve(reply.records, peer, catalog) {
			seen[s] = true
		}
	}
	// Keep resolved endpoints first so a flood of listings cannot crowd
	// them out or cause the server to reject the entire report.
	rows := slices.Collect(maps.Keys(seen))
	slices.SortFunc(rows, compare)
	if len(rows) >= MaxServices {
		return rows[:MaxServices]
	}
	for _, peer := range slices.SortedFunc(maps.Keys(a), netip.Addr.Compare) {
		for _, name := range slices.Sorted(maps.Keys(a[peer].listed)) {
			rows = append(rows, Service{Address: peer, Type: name})
			if len(rows) == MaxServices {
				return rows
			}
		}
	}
	return rows
}

func compare(a, b Service) int {
	return cmp.Or(a.Address.Compare(b.Address), strings.Compare(a.Type, b.Type),
		cmp.Compare(a.Port, b.Port), strings.Compare(a.Model, b.Model), strings.Compare(a.Version, b.Version))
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
		rows = append(rows, Service{Address: peer, Type: service, Port: srv.Port,
			Model:   model(catalog.MDNSModelKeys[service], txt[instance]),
			Version: capability.MDNSTXTVersion(service, txt[instance])})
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
			if ok && strings.EqualFold(k, key) && ValidModel(v) {
				return v
			}
		}
	}
	return ""
}

// ValidModel checks a trimmed model in the DNS-SD browser and the import.
func ValidModel(value string) bool {
	return value != "" && len(value) <= maxModelBytes && strings.TrimSpace(value) == value &&
		utf8.ValidString(value) && strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func matches(instance, owner, service string) bool {
	return owner == service+".local." && strings.HasSuffix(instance, "."+owner)
}
