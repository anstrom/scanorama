package db

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const (
	ipv4Bits = 32
	ipv6Bits = 128
)

// ExclusionList is a set of excluded address ranges that discovery and
// scanning must not probe.
type ExclusionList []*net.IPNet

// ParseExclusionList parses CIDRs and bare IP addresses into an
// ExclusionList, skipping entries that are neither.
func ParseExclusionList(entries []string) ExclusionList {
	list := make(ExclusionList, 0, len(entries))
	for _, entry := range entries {
		if n := parseTargetNet(entry); n != nil {
			list = append(list, n)
		}
	}
	return list
}

// Contains reports whether ip lies in one of the excluded ranges.
func (l ExclusionList) Contains(ip net.IP) bool {
	for _, n := range l {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// CoversTarget reports whether every address of target, an IP address or a
// CIDR, is excluded by a single range. Hostnames are never covered.
func (l ExclusionList) CoversTarget(target string) bool {
	t := parseTargetNet(target)
	if t == nil {
		return false
	}
	targetOnes, targetBits := t.Mask.Size()
	for _, n := range l {
		ones, bits := n.Mask.Size()
		if bits == targetBits && ones <= targetOnes && n.Contains(t.IP) {
			return true
		}
	}
	return false
}

// TargetCoverage builds a predicate that recognizes targets covered by the
// union of the exclusions. Two excluded sibling prefixes cover their parent.
func (l ExclusionList) TargetCoverage() func(string) bool {
	covered := make(map[netip.Prefix]bool)
	children := make(map[netip.Prefix]int)
	for _, network := range l {
		prefix, err := netip.ParsePrefix(network.String())
		if err != nil {
			continue
		}
		for !covered[prefix] {
			covered[prefix] = true
			if prefix.Bits() == 0 {
				break
			}
			prefix = netip.PrefixFrom(prefix.Addr(), prefix.Bits()-1).Masked()
			children[prefix]++
			if children[prefix] < 2 {
				break
			}
		}
	}
	matches := func(prefix netip.Prefix) bool {
		for bits := prefix.Bits(); bits >= 0; bits-- {
			if covered[netip.PrefixFrom(prefix.Addr(), bits).Masked()] {
				return true
			}
		}
		return false
	}
	return func(target string) bool {
		if network := parseTargetNet(target); network != nil {
			prefix, err := netip.ParsePrefix(network.String())
			return err == nil && matches(prefix)
		}
		first, last, count := octetBounds(target)
		// Scan targets are bounded at 65,536 addresses. Beyond that, let
		// the size validation reject the request before enumerating it.
		const maxScanRange = 1 << 16
		return count > 0 && count <= maxScanRange && coversOctetRange(first, last, matches)
	}
}

// OctetRangeSize counts an IPv4 nmap target with a literal or inclusive range
// in each octet. A zero size means the target is not in this format.
func OctetRangeSize(target string) int {
	_, _, count := octetBounds(target)
	return count
}

func octetBounds(target string) (first, last [net.IPv4len]byte, count int) {
	parts := strings.Split(target, ".")
	if len(parts) != len(first) {
		return first, last, 0
	}
	count = 1
	for i, part := range parts {
		lo, hi, found := strings.Cut(part, "-")
		if !found {
			hi = lo
		}
		from, loErr := strconv.ParseUint(lo, 10, 8)
		to, hiErr := strconv.ParseUint(hi, 10, 8)
		if loErr != nil || hiErr != nil || from > to {
			return first, last, 0
		}
		first[i], last[i] = byte(from), byte(to)
		count *= int(to-from) + 1
	}
	return first, last, count
}

func coversOctetRange(first, last [net.IPv4len]byte, matches func(netip.Prefix) bool) bool {
	address := first
	for {
		if !matches(netip.PrefixFrom(netip.AddrFrom4(address), ipv4Bits)) {
			return false
		}
		if address == last {
			return true
		}
		for i := len(address) - 1; i >= 0; i-- {
			if address[i] < last[i] {
				address[i]++
				break
			}
			address[i] = first[i]
		}
	}
}

// Strings returns the ranges in CIDR notation.
func (l ExclusionList) Strings() []string {
	out := make([]string, len(l))
	for i, n := range l {
		out[i] = n.String()
	}
	return out
}

// parseTargetNet parses a CIDR, or an IP address as a single-address
// network, normalized to its network address. It returns nil otherwise.
func parseTargetNet(target string) *net.IPNet {
	target = strings.TrimSpace(target)
	if strings.Contains(target, "/") {
		_, n, err := net.ParseCIDR(target)
		if err != nil {
			return nil
		}
		// An IPv4-mapped IPv6 network is the IPv4 network it maps.
		if ones, bits := n.Mask.Size(); bits == ipv6Bits && ones >= ipv6Bits-ipv4Bits {
			if v4 := n.IP.To4(); v4 != nil {
				return &net.IPNet{IP: v4, Mask: net.CIDRMask(ones-(ipv6Bits-ipv4Bits), ipv4Bits)}
			}
		}
		return n
	}
	ip := net.ParseIP(target)
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return &net.IPNet{IP: v4, Mask: net.CIDRMask(ipv4Bits, ipv4Bits)}
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(ipv6Bits, ipv6Bits)}
}

// splitTargets returns the targets that are IP addresses or CIDRs, in CIDR
// notation with host bits cleared so they can be cast to cidr in SQL, and
// whether any other (hostname) target is present.
func splitTargets(targets []string) (cidrs []string, hasHostname bool) {
	cidrs = make([]string, 0, len(targets))
	for _, target := range targets {
		if n := parseTargetNet(target); n != nil {
			cidrs = append(cidrs, n.String())
		} else if strings.TrimSpace(target) != "" {
			hasHostname = true
		}
	}
	return cidrs, hasHostname
}
