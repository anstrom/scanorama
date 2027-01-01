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

// WithProbes binds one engine to local jobs without changing the caller's
// configuration or enabling collection on an imported report.
func WithProbes(engine *probe.Engine, run ScanJobExecutor) ScanJobExecutor {
	return func(ctx context.Context, cfg *ScanConfig, database *db.DB) (*ScanResult, error) {
		local := *cfg
		local.Probes = nil
		if database != nil && cfg.Source != db.ScanSourceRemote {
			local.Probes = engine
		}
		return run(ctx, &local, database)
	}
}

// Skip network policy queries when no stored host covered a plugin endpoint.
func hasProbeCandidates(hosts []Host, ports []probe.Endpoint) bool {
	for i := range hosts {
		if hosts[i].Status != db.HostStatusUp {
			continue
		}
		for _, port := range ports {
			if hosts[i].probePortState(port) != probe.Ineligible {
				return true
			}
		}
	}
	return false
}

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
	prefixes, err := probePrefixes(ctx, networks, cfg.Targets, hosts)
	if err != nil {
		logging.Warn("skipping identification plugins: network boundaries unavailable", "error", err)
		return nil
	}
	repo := db.NewHostRepository(database)
	ids := make([]uuid.UUID, len(hosts))
	for i := range hosts {
		ids[i] = hosts[i].ID
	}
	facts, err := repo.ProbeEvidence(ctx, ids)
	if err != nil {
		logging.Warn("skipping identification plugins: host evidence unavailable", "error", err)
		return nil
	}
	for i := range hosts {
		if e, ok := facts[hosts[i].ID]; ok {
			hosts[i].Evidence = e
			configureRunProbe(ctx, database, cfg, &hosts[i])
			hosts[i].CanProbe = repo.CanProbeHost
		}
	}
	return cfg.Probes.Run(ctx, hosts, prefixes)
}

func configureRunProbe(ctx context.Context, database *db.DB, cfg *ScanConfig, host *probe.Host) {
	if cfg.smartRunPlugin == "" || cfg.ScanID == nil {
		return
	}
	host.OnlyPlugin = cfg.smartRunPlugin
	host.Evidence.IgnoreReplyWait = true
	host.Report = func(outcome string) {
		reportRunCheck(ctx, database, cfg, cfg.smartRunPlugin, outcome)
	}
}

// Only use the exact host/address pairs accepted by storeHostResults.
// Never resolve a hostname again or follow an address from a plugin reply.
func pluginHosts(cfg *ScanConfig, stored []*db.Host, observations []Host) []probe.Host {
	var networkID uuid.UUID
	if cfg.NetworkID != nil {
		networkID = *cfg.NetworkID
	}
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
		mac, ok := probeMAC(h, obs.MACAddress)
		if !ok {
			continue
		}
		hosts = append(hosts, probe.Host{
			ID: h.ID, Address: ip, MAC: mac, PortState: obs.probePortState, NetworkID: networkID,
		})
	}
	return hosts
}

// Use the stored address when nmap sees no MAC on a routed network.
// Contradictory addresses leave ownership ambiguous.
func probeMAC(h *db.Host, observed string) (string, bool) {
	if h.MACAddress == nil {
		return observed, true
	}
	stored := h.MACAddress.String()
	return stored, observed == "" || strings.EqualFold(observed, stored)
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
func (h *Host) probePortState(port probe.Endpoint) probe.State {
	for i := range h.Ports {
		p := &h.Ports[i]
		if p.Protocol == port.Protocol && p.Number == port.Port {
			return probeState(p.State, p.openOrFiltered)
		}
	}
	for _, f := range h.folded {
		if f.contains(port.Protocol, int(port.Port)) {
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

func probePrefixes(ctx context.Context, networks *db.NetworkRepository,
	targets []string, hosts []probe.Host) ([]netip.Prefix, error) {
	registered, err := networks.ListNetworks(ctx, db.NetworkFilters{})
	if err != nil {
		return nil, err
	}
	validateProbeNetworks(hosts, registered)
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
	// Local interfaces and explicit scan targets below are not configured networks.
	for i := range hosts {
		hosts[i].ConfiguredNetworks = prefixes[:len(prefixes):len(prefixes)]
	}
	for _, addr := range local {
		add(addr.String())
	}
	for _, target := range targets {
		add(strings.TrimSpace(target))
	}
	return prefixes, nil
}

// A multi-target job may inherit the network of its first target.
// Keep that provenance only for addresses inside the recorded network.
func validateProbeNetworks(hosts []probe.Host, registered []*db.Network) {
	byID := make(map[uuid.UUID]*db.Network, len(registered))
	for _, network := range registered {
		byID[network.ID] = network
	}
	for i := range hosts {
		h := &hosts[i]
		if n := byID[h.NetworkID]; n == nil || !n.CIDR.Contains(h.Address.AsSlice()) {
			h.NetworkID = uuid.Nil
		}
	}
}
