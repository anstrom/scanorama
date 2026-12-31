package nmapexec

import (
	"errors"
	"net/netip"
	"strings"

	"github.com/Ullaakut/nmap/v3"
)

// RejectZoneID rejects a scoped IPv6 target. A zone names an interface on
// the machine that starts nmap, which may differ from the caller's machine.
func RejectZoneID(target string) error {
	host, _, _ := strings.Cut(strings.TrimSpace(target), "/")
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && addr.Zone() != "" {
		return errors.New("IPv6 zone IDs are not supported in scan or discovery targets")
	}
	return nil
}

// IsIPv6Target reports whether a normalized target is an IPv6 literal or CIDR.
// Hostnames retain nmap's default IPv4 resolution.
func IsIPv6Target(target string) bool {
	host, _, _ := strings.Cut(target, "/")
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

// NormalizeTarget unwraps bracketed IP literals and canonicalizes mapped
// IPv4 networks the same way Scanorama's exclusion and inventory lookups do.
func NormalizeTarget(target string) string {
	target = strings.TrimSpace(target)
	host, mask, hasMask := strings.Cut(target, "/")
	if unwrapped, ok := strings.CutPrefix(host, "["); ok {
		host = strings.TrimSuffix(unwrapped, "]")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return target
	}
	if !hasMask {
		return addr.Unmap().String()
	}
	target = host + "/" + mask
	if prefix, err := netip.ParsePrefix(target); err == nil && addr.Is4In6() {
		unmapped := addr.Unmap()
		mappedBits := addr.BitLen() - unmapped.BitLen()
		if prefix.Bits() >= mappedBits {
			return netip.PrefixFrom(unmapped, prefix.Bits()-mappedBits).String()
		}
	}
	return target
}

// IPv6Prefix parses an IPv6 CIDR after applying the target normalization.
func IPv6Prefix(target string) (netip.Prefix, bool) {
	prefix, err := netip.ParsePrefix(NormalizeTarget(target))
	return prefix, err == nil && prefix.Addr().Is6()
}

// CheckTargets reports an nmap run that accepted no targets. Addresses that
// nmap found down still count as accepted.
func CheckTargets(run *nmap.Run, warnings []string) error {
	if run != nil {
		if err := noTargetsError(run, warnings); err != nil {
			return err
		}
		if run.Stats.Hosts.Total > 0 || len(run.Hosts) > 0 {
			return nil
		}
	}
	return ErrNoTargets
}
