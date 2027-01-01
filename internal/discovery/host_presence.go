package discovery

import (
	"context"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/Ullaakut/nmap/v4"
)

const presenceTimeout = 3 * time.Second

// HostSilent checks one address without recording a sighting or changing its
// status. Nmap uses ARP (neighbor discovery for IPv6) on the local link and
// ICMP echo elsewhere. Only a completed privileged probe can confirm silence.
func (e *Engine) HostSilent(ctx context.Context, ip net.IP) (bool, error) {
	if ip == nil {
		return false, fmt.Errorf("host discovery needs an IP address")
	}
	ctx, cancel := context.WithTimeout(ctx, presenceTimeout)
	defer cancel()

	target := ip.String()
	excluded, err := e.targetExclusions(ctx, target)
	if err != nil || excluded.Contains(ip) {
		return false, err
	}
	cfg := &Config{Method: methodPing, skipReverseDNS: true}
	result, err := e.nmapDiscoveryWithTargets(ctx, []string{target}, cfg, presenceTimeout)
	if err != nil || !result.silent || result.unprivileged || ctx.Err() != nil {
		return false, err
	}
	return !slices.ContainsFunc(result.run.Hosts, func(host nmap.Host) bool { return host.TimedOut }), nil
}
