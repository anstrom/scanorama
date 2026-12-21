package discovery

import (
	"net"
	"strings"
)

const (
	ethernetMACLen     = 6
	macMulticastBit    = 0x01
	macLocallyAdminBit = 0x02
)

// virtualRouterMACPrefixes lists well-known FHRP MAC prefixes (VRRP, HSRP,
// GLBP) whose MACs can float between routers independently of a single host.
var virtualRouterMACPrefixes = []string{
	"00:00:5e:00:01:", "00:00:5e:00:02:", // VRRP
	"00:00:0c:07:ac:", "00:00:0c:9f:f", "00:05:73:a0:0", // HSRP
	"00:07:b4:00:", "00:07:b4:01:", "00:07:b4:02:", "00:07:b4:03:", // GLBP
}

// normalizeSweepMAC parses raw and returns a lowercase colon-separated MAC, or
// "" when raw is empty or not a valid 6-byte Ethernet MAC.
func normalizeSweepMAC(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	hw, err := net.ParseMAC(trimmed)
	if err != nil || len(hw) != ethernetMACLen {
		return ""
	}
	return strings.ToLower(hw.String())
}

// countSweepMACs returns how many distinct IPs reported each normalized MAC
// within a single discovery sweep. A count > 1 indicates a shared/proxy-ARP
// MAC that must never trigger automatic DHCP host moves.
func countSweepMACs(results []Result) map[string]int {
	ipsByMAC := make(map[string]map[string]struct{})
	for i := range results {
		mac := normalizeSweepMAC(results[i].MACAddress)
		if mac == "" || results[i].IPAddress == nil {
			continue
		}
		ip := results[i].IPAddress.String()
		if ipsByMAC[mac] == nil {
			ipsByMAC[mac] = make(map[string]struct{})
		}
		ipsByMAC[mac][ip] = struct{}{}
	}
	counts := make(map[string]int, len(ipsByMAC))
	for mac, ips := range ipsByMAC {
		counts[mac] = len(ips)
	}
	return counts
}

// isEligibleMoveMAC reports whether rawMAC is a unique, globally administered,
// unicast, non-virtual-router hardware MAC that answered for exactly one IP in
// this discovery sweep.
func isEligibleMoveMAC(rawMAC string, macIPCounts map[string]int) bool {
	mac := normalizeSweepMAC(rawMAC)
	if mac == "" || mac == "00:00:00:00:00:00" || macIPCounts[mac] != 1 {
		return false
	}
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != ethernetMACLen {
		return false
	}
	if hw[0]&macMulticastBit != 0 || hw[0]&macLocallyAdminBit != 0 {
		return false
	}
	for _, prefix := range virtualRouterMACPrefixes {
		if strings.HasPrefix(mac, prefix) {
			return false
		}
	}
	return true
}
