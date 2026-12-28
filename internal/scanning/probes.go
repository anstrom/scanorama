package scanning

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/logging"
)

// The scan has returned by the time background enrichment runs. Give the
// whole batch a deadline independent of the completed nmap invocation.
const pluginEnrichmentTimeout = time.Minute

func runPluginEnrichment(ctx context.Context, database *db.DB, cfg *ScanConfig,
	stored []*db.Host, observations []Host) []uuid.UUID {
	if !cfg.Probes.Enabled() || cfg.Source == db.ScanSourceRemote ||
		len(stored) != len(observations) || len(cfg.Targets) == 0 {
		return nil
	}
	defer func() {
		if recover() != nil {
			logging.Warn("skipping identification plugins after a policy lookup panic")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, pluginEnrichmentTimeout)
	defer cancel()
	networks := db.NewNetworkRepository(database)
	// A long scan can outlive a policy change. Honor both the exclusions
	// in effect at scan start and those applicable to the actual addresses now.
	hosts := pluginHosts(cfg, stored, observations)
	if len(hosts) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(hosts))
	addresses := make([]string, len(hosts))
	for i, h := range hosts {
		ids[i], addresses[i] = h.ID, h.Address.String()
	}
	excluded, err := networks.ApplicableExclusions(ctx, addresses)
	if err != nil {
		logging.Warn("skipping identification plugins: exclusions unavailable", "error", err)
		return nil
	}
	prefixes, err := probePrefixes(ctx, networks, cfg.Targets)
	if err != nil {
		logging.Warn("skipping identification plugins: network boundaries unavailable", "error", err)
		return nil
	}
	current, err := db.NewHostRepository(database).CurrentHostAddresses(ctx, ids)
	if err != nil {
		logging.Warn("skipping identification plugins: host addresses unavailable", "error", err)
		return nil
	}
	allowed := hosts[:0]
	for _, h := range hosts {
		ip := net.IP(h.Address.AsSlice())
		if current[h.ID].Equal(ip) && !excluded.Contains(ip) {
			allowed = append(allowed, h)
		}
	}
	return cfg.Probes.Run(ctx, allowed, prefixes)
}

// Only use the exact host/address pairs accepted by storeHostResults.
// Never resolve a hostname again or follow an address from a plugin reply.
func pluginHosts(cfg *ScanConfig, stored []*db.Host, observations []Host) []probe.Host {
	excluded := db.ParseExclusionList(cfg.Exclusions)
	inScope := probeScope(cfg.Targets)
	hosts := make([]probe.Host, 0, len(stored))
	for i, h := range stored {
		obs := &observations[i]
		if obs.remote || obs.Status != db.HostStatusUp || h.Status != db.HostStatusUp ||
			h.IPVacated || h.IgnoreScanning || excluded.Contains(h.IPAddress.IP) {
			continue
		}
		ip, err := netip.ParseAddr(obs.Address)
		if err != nil || !ip.Is4() || ip.String() != h.IPAddress.String() {
			continue
		}
		if !inScope(ip, obs.targetName) {
			continue
		}
		mac := obs.MACAddress
		if h.MACAddress != nil {
			if mac != "" && !strings.EqualFold(mac, h.MACAddress.String()) {
				continue
			}
			mac = h.MACAddress.String()
		}
		hosts = append(hosts, probe.Host{ID: h.ID, Address: ip, MAC: mac, UDPState: obs.probeUDPState})
	}
	return hosts
}

// A hostname target must be the name supplied to nmap. A PTR record, or
// an unrelated hostname elsewhere in a mixed scan, cannot grant access.
func probeScope(targets []string) func(netip.Addr, string) bool {
	addresses := make(map[netip.Addr]bool)
	names := make(map[string]bool)
	var networks []netip.Prefix
	for _, target := range targets {
		target = strings.TrimSpace(target)
		prefix, ok := targetPrefix(target)
		switch {
		case !ok:
			names[strings.ToLower(strings.TrimSuffix(target, "."))] = true
		case prefix.IsSingleIP():
			addresses[prefix.Addr()] = true
		default:
			networks = append(networks, prefix)
		}
	}
	return func(ip netip.Addr, name string) bool {
		if addresses[ip] || (name != "" && names[strings.ToLower(strings.TrimSuffix(name, "."))]) {
			return true
		}
		for _, network := range networks {
			if network.Contains(ip) {
				return true
			}
		}
		return false
	}
}

// Check explicit observations first. Nmap may summarize large ranges in
// extraports, where filtered alone still does not authorize a follow-up.
func (h *Host) probeUDPState(port uint16) probe.State {
	for i := range h.Ports {
		p := &h.Ports[i]
		if p.Protocol == scanTypeUDP && p.Number == port {
			return probeState(p.State, p.openOrFiltered)
		}
	}
	for _, f := range h.folded {
		if f.contains(scanTypeUDP, int(port)) {
			return probeState(f.State, f.openOrFiltered)
		}
	}
	return probe.Ineligible
}

func probeState(state string, openOrFiltered bool) probe.State {
	if state == portStateOpen {
		return probe.Open
	}
	if openOrFiltered && state == portStateFiltered {
		return probe.OpenOrFiltered
	}
	return probe.Ineligible
}

func probePrefixes(ctx context.Context, networks *db.NetworkRepository, targets []string) ([]netip.Prefix, error) {
	registered, err := networks.ListNetworks(ctx, db.NetworkFilters{})
	if err != nil {
		return nil, err
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	prefixes := make([]netip.Prefix, 0, len(registered)+len(local))
	add := func(s string) {
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is4() {
			prefixes = append(prefixes, p)
		}
	}
	for _, n := range registered {
		add(n.CIDR.String())
	}
	for _, addr := range local {
		add(addr.String())
	}
	for _, target := range targets {
		add(strings.TrimSpace(target))
	}
	return prefixes, nil
}
