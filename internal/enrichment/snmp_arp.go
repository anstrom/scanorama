package enrichment

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gosnmp/gosnmp"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/oui"
)

// ARP table OIDs. ipNetToPhysicalPhysAddress (IP-MIB, RFC 4293) carries IPv4
// and IPv6 neighbors; ipNetToMediaPhysAddress (RFC 1213) is the older
// IPv4-only table that some routers still serve alone.
const (
	oidIPNetToPhysicalPhysAddress = ".1.3.6.1.2.1.4.35.1.4"
	oidIPNetToMediaPhysAddress    = ".1.3.6.1.2.1.4.22.1.2"
)

// InetAddressType values (RFC 4001) used in the ipNetToPhysicalTable index.
const (
	inetAddressTypeIPv4 = 1
	inetAddressTypeIPv6 = 2
)

// ipNetToMediaIndexParts is the ipNetToMediaTable index length: ifIndex
// followed by the four octets of the IPv4 address.
const ipNetToMediaIndexParts = 1 + net.IPv4len

// ipNetToPhysicalIndexHeader is the ipNetToPhysicalTable index before the
// address octets: ifIndex, address type and address length.
const ipNetToPhysicalIndexHeader = 3

// routerARPSweepTimeout bounds the router ARP enrichment that follows one
// discovery sweep: every gateway walk and host update it makes.
const routerARPSweepTimeout = 2 * time.Minute

// maxIPsPerRouterMAC is how many addresses one MAC may answer for in a
// gateway's ARP table before it is taken for proxy ARP (a router or firewall
// answering for hosts behind it) and none of them get it.
const maxIPsPerRouterMAC = 4

// ARPEntry is one neighbor from a gateway's ARP or neighbor table.
type ARPEntry struct {
	IP  net.IP
	MAC net.HardwareAddr
}

// SNMPWalker walks a subtree of a device's MIB. *gosnmp.GoSNMP is one; tests
// substitute their own, so no walk touches the network.
type SNMPWalker interface {
	BulkWalkAll(rootOid string) ([]gosnmp.SnmpPDU, error)
}

// WalkARPTable reads a gateway's ARP table for the network ipNet:
// ipNetToPhysicalTable, and for an IPv4 network whose addresses that table
// does not list, the IPv4-only ipNetToMediaTable. A walk that fails part way
// is discarded whole: a partial table can hide the other addresses of a
// proxy-ARP MAC. It returns an error when no table could be walked.
func WalkARPTable(w SNMPWalker, ipNet *net.IPNet) ([]ARPEntry, error) {
	pdus, modernErr := w.BulkWalkAll(oidIPNetToPhysicalPhysAddress)
	ipv4 := ipNet.IP.To4() != nil
	if modernErr == nil {
		entries := ParseIPNetToPhysical(pdus)
		if !ipv4 || anyInNetwork(entries, ipNet) {
			return entries, nil
		}
	} else if !ipv4 {
		return nil, fmt.Errorf("walk ipNetToPhysicalTable: %w", modernErr)
	}
	pdus, legacyErr := w.BulkWalkAll(oidIPNetToMediaPhysAddress)
	if legacyErr != nil {
		if modernErr != nil {
			return nil, fmt.Errorf("walk arp tables: %w", stderrors.Join(modernErr, legacyErr))
		}
		return nil, fmt.Errorf("walk ipNetToMediaTable: %w", legacyErr)
	}
	return ParseIPNetToMedia(pdus), nil
}

// anyInNetwork reports whether an entry's address is inside ipNet.
func anyInNetwork(entries []ARPEntry, ipNet *net.IPNet) bool {
	for _, e := range entries {
		if ipNet.Contains(e.IP) {
			return true
		}
	}
	return false
}

// ParseIPNetToPhysical reads ipNetToPhysicalPhysAddress PDUs, indexed
// <ifIndex>.<addrType>.<addrLen>.<address octets...>, into ARP entries. It
// keeps IPv4 and IPv6 addresses and skips zoned ones, malformed indexes and
// MACs that cannot name one host.
func ParseIPNetToPhysical(pdus []gosnmp.SnmpPDU) []ARPEntry {
	entries := make([]ARPEntry, 0, len(pdus))
	for _, pdu := range pdus {
		index, ok := oidIndex(pdu.Name, oidIPNetToPhysicalPhysAddress)
		if !ok || len(index) < ipNetToPhysicalIndexHeader {
			continue
		}
		ip := physicalIndexIP(index[1], index[2], index[ipNetToPhysicalIndexHeader:])
		if ip == nil {
			continue
		}
		if mac := hostMAC(pdu.Value); mac != nil {
			entries = append(entries, ARPEntry{IP: ip, MAC: mac})
		}
	}
	return entries
}

// ParseIPNetToMedia reads ipNetToMediaPhysAddress PDUs, indexed
// <ifIndex>.<a>.<b>.<c>.<d>, into ARP entries, skipping malformed indexes and
// MACs that cannot name one host.
func ParseIPNetToMedia(pdus []gosnmp.SnmpPDU) []ARPEntry {
	entries := make([]ARPEntry, 0, len(pdus))
	for _, pdu := range pdus {
		index, ok := oidIndex(pdu.Name, oidIPNetToMediaPhysAddress)
		if !ok || len(index) != ipNetToMediaIndexParts {
			continue
		}
		ip := octetsIP(index[1:])
		if ip == nil {
			continue
		}
		if mac := hostMAC(pdu.Value); mac != nil {
			entries = append(entries, ARPEntry{IP: ip, MAC: mac})
		}
	}
	return entries
}

// oidIndex returns the sub-identifiers of oid after column, or false when oid
// is not under column or a sub-identifier is not a number.
func oidIndex(oid, column string) ([]uint64, bool) {
	oid = "." + strings.TrimPrefix(oid, ".")
	rest, ok := strings.CutPrefix(oid, column+".")
	if !ok || rest == "" {
		return nil, false
	}
	parts := strings.Split(rest, ".")
	index := make([]uint64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, false
		}
		index[i] = n
	}
	return index, true
}

// physicalIndexIP decodes the address of an ipNetToPhysicalTable index:
// its InetAddressType, its length and its octets.
func physicalIndexIP(addrType, addrLen uint64, octets []uint64) net.IP {
	if uint64(len(octets)) != addrLen {
		return nil
	}
	switch {
	case addrType == inetAddressTypeIPv4 && addrLen == net.IPv4len,
		addrType == inetAddressTypeIPv6 && addrLen == net.IPv6len:
		return octetsIP(octets)
	default:
		return nil
	}
}

// octetsIP builds an IP from 4 or 16 sub-identifiers, each an octet.
func octetsIP(octets []uint64) net.IP {
	if len(octets) != net.IPv4len && len(octets) != net.IPv6len {
		return nil
	}
	ip := make(net.IP, len(octets))
	for i, o := range octets {
		if o > math.MaxUint8 {
			return nil
		}
		ip[i] = byte(o)
	}
	return ip
}

// hostMAC returns the MAC in an SNMP PhysAddress value, or nil when it is not
// a 6-byte unicast address: an incomplete entry (all zeros), broadcast or a
// multicast group names no single host.
func hostMAC(value any) net.HardwareAddr {
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return nil
	}
	if len(raw) != macAddrBytes {
		return nil
	}
	if raw[0]&1 == 1 { // multicast bit; broadcast has it too
		return nil
	}
	allZero := true
	for _, b := range raw {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return nil
	}
	mac := make(net.HardwareAddr, macAddrBytes)
	copy(mac, raw)
	return mac
}

// routerARPNetworkStore lists gateway networks and their applicable exclusions.
// *db.NetworkRepository is one.
type routerARPNetworkStore interface {
	ListGatewayNetworks(ctx context.Context, cidr string) ([]db.GatewayNetwork, error)
	ApplicableUserExclusions(ctx context.Context, targets []string) (db.ExclusionList, error)
}

// routerARPHostStore reads and updates the hosts a gateway's ARP table may
// supply MACs for. *db.HostRepository is one.
type routerARPHostStore interface {
	ListRouterARPCandidates(ctx context.Context, cidr string) ([]db.RouterARPCandidate, error)
	SetRouterARPMAC(ctx context.Context, hostID uuid.UUID, ip, mac, vendor string) (db.RouterARPOutcome, error)
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
	RecalculateKnowledgeScore(ctx context.Context, hostID uuid.UUID) error
}

// communityResolver returns the SNMPv2c community for a network.
// *db.SNMPCredentialsRepository is one.
type communityResolver interface {
	GetEffectiveCommunity(ctx context.Context, networkID *uuid.UUID) (string, error)
}

// SNMPDialer opens an SNMP session to target. The returned function closes it.
type SNMPDialer func(ctx context.Context, target, community string) (SNMPWalker, func(), error)

// RouterARPResult reports the outcome of enrichment for one network.
type RouterARPResult struct {
	GatewayExcluded bool // the gateway was skipped because it is excluded
	Entries         int  // usable neighbors in the gateway's table
	Updated         int  // hosts given a MAC
	Conflicts       int  // hosts whose router MAC changed, recorded for review
}

// RouterARPEnricher fills MAC addresses, and through the OUI table vendors,
// for hosts on routed subnets the scanner cannot ARP, from the ARP table of
// the network's gateway read over SNMP.
type RouterARPEnricher struct {
	networks  routerARPNetworkStore
	hosts     routerARPHostStore
	creds     communityResolver
	dial      SNMPDialer
	vendorFor func(mac string) string
	logger    *slog.Logger
	inflight  sync.Map // network ID -> struct{}: one walk per network at a time
}

// NewRouterARPEnricher creates a RouterARPEnricher backed by database that
// reads gateways over SNMPv2c.
func NewRouterARPEnricher(database *db.DB, logger *slog.Logger) *RouterARPEnricher {
	return newRouterARPEnricher(
		db.NewNetworkRepository(database),
		db.NewHostRepository(database),
		db.NewSNMPCredentialsRepository(database),
		DialSNMP,
		logger,
	)
}

func newRouterARPEnricher(
	networks routerARPNetworkStore, hosts routerARPHostStore, creds communityResolver,
	dial SNMPDialer, logger *slog.Logger,
) *RouterARPEnricher {
	if logger == nil {
		logger = slog.Default()
	}
	return &RouterARPEnricher{
		networks:  networks,
		hosts:     hosts,
		creds:     creds,
		dial:      dial,
		vendorFor: oui.VendorFor,
		logger:    logger,
	}
}

// DialSNMP opens an SNMPv2c session to target that ctx can cancel.
func DialSNMP(ctx context.Context, target, community string) (SNMPWalker, func(), error) {
	g := &gosnmp.GoSNMP{
		Context:   ctx,
		Target:    target,
		Port:      snmpPort,
		Community: community,
		Version:   gosnmp.Version2c,
		Timeout:   snmpTimeout,
		Retries:   1,
		MaxOids:   gosnmp.MaxOids,
	}
	if err := g.Connect(); err != nil {
		return nil, nil, fmt.Errorf("snmp connect %s: %w", target, err)
	}
	return g, func() { _ = g.Conn.Close() }, nil
}

// OnSweep is the discovery sweep hook: it reads the gateways of the networks
// overlapping the swept range cidr, within routerARPSweepTimeout.
func (e *RouterARPEnricher) OnSweep(cidr string) {
	ctx, cancel := context.WithTimeout(context.Background(), routerARPSweepTimeout)
	defer cancel()
	e.EnrichOverlapping(ctx, cidr)
}

// EnrichOverlapping reads the gateway of every active network with one whose
// CIDR overlaps cidr, such as a range discovery just swept. Failures are
// logged: the enrichment is best effort.
func (e *RouterARPEnricher) EnrichOverlapping(ctx context.Context, cidr string) {
	networks, err := e.networks.ListGatewayNetworks(ctx, cidr)
	if err != nil {
		e.logger.Warn("router arp: listing gateway networks failed", "cidr", cidr, "error", err)
		return
	}
	for _, n := range networks {
		if ctx.Err() != nil {
			return
		}
		res, err := e.EnrichNetwork(ctx, n)
		if stderrors.Is(err, errRouterARPBusy) {
			// Overlapping sweeps are normal: the walk under way covers this one.
			e.logger.Debug("router arp: walk already running", "network", n.CIDR)
			continue
		}
		if err != nil {
			e.logger.Warn("router arp: enrichment failed",
				"network", n.CIDR, "gateway", n.GatewayIP, "error", err)
			continue
		}
		if res.GatewayExcluded {
			e.logger.Info("router arp: skipping excluded gateway", "network", n.CIDR, "gateway", n.GatewayIP)
			continue
		}
		e.logger.Info("router arp: enriched network", "network", n.CIDR, "gateway", n.GatewayIP,
			"entries", res.Entries, "updated", res.Updated, "conflicts", res.Conflicts)
	}
}

// errRouterARPBusy reports a walk of the same network already under way.
var errRouterARPBusy = stderrors.New("router arp walk already running for this network")

// EnrichNetwork walks the ARP table of n's gateway and gives each host of n
// that has no MAC the MAC its address has there. A host whose router MAC
// changed gets the new one only if it is known for that host; otherwise the
// change is recorded as a MAC conflict. A MAC seen on the scanner's segment
// is never replaced.
func (e *RouterARPEnricher) EnrichNetwork(ctx context.Context, n db.GatewayNetwork) (RouterARPResult, error) {
	if _, busy := e.inflight.LoadOrStore(n.ID, struct{}{}); busy {
		return RouterARPResult{}, errRouterARPBusy
	}
	defer e.inflight.Delete(n.ID)

	_, ipNet, err := net.ParseCIDR(n.CIDR)
	if err != nil {
		return RouterARPResult{}, fmt.Errorf("parse network cidr: %w", err)
	}
	// Security fix: check exclusions before resolving the SNMP community or dialing.
	// Include the network's own exclusions even when its gateway is outside its CIDR.
	excluded, err := e.networks.ApplicableUserExclusions(ctx, []string{n.CIDR, n.GatewayIP})
	if err != nil {
		return RouterARPResult{}, fmt.Errorf("load gateway exclusions: %w", err)
	}
	if excluded.CoversTarget(n.GatewayIP) {
		return RouterARPResult{GatewayExcluded: true}, nil
	}
	networkID := n.ID
	community, err := e.creds.GetEffectiveCommunity(ctx, &networkID)
	if err != nil {
		return RouterARPResult{}, fmt.Errorf("snmp community: %w", err)
	}
	walker, closeFn, err := e.dial(ctx, n.GatewayIP, community)
	if err != nil {
		return RouterARPResult{}, err
	}
	defer closeFn()

	entries, err := WalkARPTable(walker, ipNet)
	if err != nil {
		return RouterARPResult{}, fmt.Errorf("gateway %s: %w", n.GatewayIP, err)
	}
	macByIP := routerARPMACs(entries, ipNet)
	res := RouterARPResult{Entries: len(macByIP)}
	if len(macByIP) == 0 {
		return res, nil
	}

	candidates, err := e.hosts.ListRouterARPCandidates(ctx, n.CIDR)
	if err != nil {
		return res, fmt.Errorf("list candidate hosts: %w", err)
	}
	for _, c := range candidates {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		switch e.applyEntry(ctx, c, macByIP) {
		case db.RouterARPStored:
			res.Updated++
		case db.RouterARPConflict:
			res.Conflicts++
		case db.RouterARPUnchanged:
		}
	}
	return res, nil
}

// applyEntry applies the MAC the gateway has for candidate c and reports
// what it did. A host given a MAC gets its device type and knowledge score
// refreshed.
func (e *RouterARPEnricher) applyEntry(
	ctx context.Context, c db.RouterARPCandidate, macByIP map[string]string,
) db.RouterARPOutcome {
	ip := net.ParseIP(c.IP)
	if ip == nil {
		return db.RouterARPUnchanged
	}
	mac, ok := macByIP[ip.String()]
	// A host already on this MAC only needs the update to end a conflict.
	if !ok || strings.EqualFold(mac, c.MAC) && !c.EndableConflict {
		return db.RouterARPUnchanged
	}
	outcome, err := e.hosts.SetRouterARPMAC(ctx, c.ID, c.IP, mac, e.vendorFor(mac))
	if err != nil {
		e.logger.Warn("router arp: storing mac failed", "host_id", c.ID, "ip", c.IP, "error", err)
		return db.RouterARPUnchanged
	}
	if outcome != db.RouterARPStored {
		return outcome
	}
	if err := e.hosts.RefreshDeviceType(ctx, c.ID); err != nil {
		e.logger.Warn("router arp: device type refresh failed", "host_id", c.ID, "error", err)
	}
	if err := e.hosts.RecalculateKnowledgeScore(ctx, c.ID); err != nil {
		e.logger.Warn("router arp: knowledge score update failed", "host_id", c.ID, "error", err)
	}
	return db.RouterARPStored
}

// routerARPMACs maps each address of entries inside ipNet to its MAC. A MAC
// that answers for more than maxIPsPerRouterMAC addresses is proxy ARP, not a
// host, and is left out; so is an address listed with two different MACs.
func routerARPMACs(entries []ARPEntry, ipNet *net.IPNet) map[string]string {
	macsByIP := make(map[string]map[string]struct{})
	ipsByMAC := make(map[string]int)
	for _, e := range entries {
		if !ipNet.Contains(e.IP) {
			continue
		}
		ip, mac := e.IP.String(), e.MAC.String()
		if macsByIP[ip] == nil {
			macsByIP[ip] = make(map[string]struct{})
		}
		if _, seen := macsByIP[ip][mac]; !seen {
			macsByIP[ip][mac] = struct{}{}
			ipsByMAC[mac]++
		}
	}
	out := make(map[string]string, len(macsByIP))
	for ip, macs := range macsByIP {
		if len(macs) != 1 {
			continue
		}
		for mac := range macs {
			if ipsByMAC[mac] <= maxIPsPerRouterMAC {
				out[ip] = mac
			}
		}
	}
	return out
}
