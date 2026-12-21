package dnszone

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/miekg/dns"
)

// MaxCNAMEDepth bounds how many CNAME hops ResolveCNAMEs follows.
const MaxCNAMEDepth = 8

// MaxZoneRecords caps the records a sync keeps, CNAME expansions included, so
// a huge zone, or CNAMEs fanning in on a name with many addresses, cannot
// exhaust memory.
const MaxZoneRecords = 200_000

// ErrTooManyRecords is returned for a zone past its record cap.
var ErrTooManyRecords = stderrors.New("zone has too many records")

// ctxCheckInterval is how many steps of CNAME resolution run between checks
// of the caller's context.
const ctxCheckInterval = 1024

// NormalizeName lowercases a DNS name and drops its trailing dot.
func NormalizeName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// InZone reports whether the normalized name is zone or a name below it.
func InZone(name, zone string) bool {
	return name == zone || strings.HasSuffix(name, "."+zone)
}

// ResolveCNAMEs sets ResolvedIP on address records and resolves each CNAME
// through the zone's own records: a CNAME whose chain ends at names with
// addresses becomes one record per address (a round-robin target with two
// addresses gives two), and a CNAME that leaves the zone, dangles, loops or
// runs past MaxCNAMEDepth stays one record without an address. Records keep
// their order; a CNAME's expansions are sorted by address.
//
// The result holds at most maxRecords records (no cap when maxRecords <= 0):
// past it, the error wraps ErrTooManyRecords. Resolution stops with ctx's
// error when ctx ends.
func ResolveCNAMEs(ctx context.Context, records []Record, maxRecords int) ([]Record, error) {
	r := newCNAMEResolver(ctx, records, maxRecords)
	out := make([]Record, 0, len(records))
	for _, rec := range records {
		if err := r.tick(); err != nil {
			return nil, err
		}
		var ips []netip.Addr
		if rec.Type == TypeCNAME {
			var err error
			if ips, err = r.resolve(rec.Value); err != nil {
				return nil, err
			}
		}
		if maxRecords > 0 && len(out)+max(len(ips), 1) > maxRecords {
			return nil, fmt.Errorf("%w: more than %d after CNAME expansion", ErrTooManyRecords, maxRecords)
		}
		switch {
		case rec.Type != TypeCNAME:
			out = append(out, rec)
		case len(ips) == 0:
			rec.ResolvedIP = netip.Addr{}
			out = append(out, rec)
		default:
			for _, ip := range ips {
				expanded := rec
				expanded.ResolvedIP = ip
				out = append(out, expanded)
			}
		}
	}
	return out, nil
}

// memoKey names the addresses a name leads to from one hop of a chain: with
// the depth bound, what a name resolves to depends on how deep it is reached.
type memoKey struct {
	name  string
	depth int
}

// cnameResolver follows CNAME chains through a zone's own records. Each
// (name, depth) resolves once, so CNAMEs fanning in on a shared target cost
// one resolution of it, and resolved address sets are shared, not copied.
type cnameResolver struct {
	ctx        context.Context
	maxRecords int
	addrs      map[string][]netip.Addr // sorted, distinct
	targets    map[string][]string     // distinct
	memo       map[memoKey][]netip.Addr
	steps      int
}

// newCNAMEResolver sets ResolvedIP on the address records of records and
// indexes their addresses and CNAME targets by owner.
func newCNAMEResolver(ctx context.Context, records []Record, maxRecords int) *cnameResolver {
	r := &cnameResolver{
		ctx:        ctx,
		maxRecords: maxRecords,
		addrs:      make(map[string][]netip.Addr),
		targets:    make(map[string][]string),
		memo:       make(map[memoKey][]netip.Addr),
	}
	seenAddr := make(map[string]map[netip.Addr]struct{})
	seenTarget := make(map[string]map[string]struct{})
	for i := range records {
		rec := &records[i]
		switch rec.Type {
		case TypeA, TypeAAAA:
			ip, err := netip.ParseAddr(rec.Value)
			if err != nil {
				continue
			}
			rec.ResolvedIP = ip.Unmap()
			if addSeen(seenAddr, rec.FQDN, rec.ResolvedIP) {
				r.addrs[rec.FQDN] = append(r.addrs[rec.FQDN], rec.ResolvedIP)
			}
		case TypeCNAME:
			if addSeen(seenTarget, rec.FQDN, rec.Value) {
				r.targets[rec.FQDN] = append(r.targets[rec.FQDN], rec.Value)
			}
		}
	}
	for _, ips := range r.addrs {
		sortAddrs(ips)
	}
	return r
}

// addSeen adds v to owner's set in seen; false when it was there already.
func addSeen[K, V comparable](seen map[K]map[V]struct{}, owner K, v V) bool {
	set, ok := seen[owner]
	if !ok {
		set = make(map[V]struct{})
		seen[owner] = set
	}
	if _, dup := set[v]; dup {
		return false
	}
	set[v] = struct{}{}
	return true
}

func sortAddrs(ips []netip.Addr) {
	sort.Slice(ips, func(i, j int) bool { return ips[i].Less(ips[j]) })
}

// tick counts a step and, every ctxCheckInterval steps, checks the context.
func (r *cnameResolver) tick() error {
	r.steps++
	if r.steps%ctxCheckInterval == 0 {
		return r.ctx.Err()
	}
	return nil
}

// resolve returns the sorted, distinct addresses name leads to as a CNAME's
// target. The slice may be shared: callers must not modify it.
func (r *cnameResolver) resolve(name string) ([]netip.Addr, error) {
	return r.follow(name, 1)
}

// follow returns the addresses of name, the depth-th hop of a chain. A name
// with addresses ends its chain; a CNAME loop ends at the depth bound, and
// reaches no address a loop-free path within the bound would not.
func (r *cnameResolver) follow(name string, depth int) ([]netip.Addr, error) {
	if depth > MaxCNAMEDepth {
		return nil, nil
	}
	if ips, ok := r.addrs[name]; ok {
		return ips, nil
	}
	key := memoKey{name: name, depth: depth}
	if ips, ok := r.memo[key]; ok {
		return ips, nil
	}
	if err := r.tick(); err != nil {
		return nil, err
	}

	var result []netip.Addr
	var seen map[netip.Addr]struct{}
	for _, next := range r.targets[name] {
		ips, err := r.follow(next, depth+1)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			continue
		}
		if result == nil {
			result = ips // shared until a second target adds to it
			continue
		}
		result, seen, err = r.mergeAddrs(result, seen, ips)
		if err != nil {
			return nil, err
		}
	}
	if seen != nil {
		sortAddrs(result)
	}
	r.memo[key] = result
	return result, nil
}

// mergeAddrs merges ips into result while deduplicating, checking cancellation,
// and enforcing r.maxRecords before any full-slice copy or sort.
func (r *cnameResolver) mergeAddrs(
	result []netip.Addr, seen map[netip.Addr]struct{}, ips []netip.Addr,
) ([]netip.Addr, map[netip.Addr]struct{}, error) {
	if r.maxRecords > 0 && len(result) > r.maxRecords {
		return nil, nil, fmt.Errorf("%w: more than %d after CNAME expansion", ErrTooManyRecords, r.maxRecords)
	}
	if seen == nil {
		seen = make(map[netip.Addr]struct{}, len(result))
		copied := make([]netip.Addr, 0, len(result))
		for _, ip := range result {
			if err := r.tick(); err != nil {
				return nil, nil, err
			}
			seen[ip] = struct{}{}
			copied = append(copied, ip)
		}
		result = copied
	}
	for _, ip := range ips {
		if err := r.tick(); err != nil {
			return nil, nil, err
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		result = append(result, ip)
		if r.maxRecords > 0 && len(result) > r.maxRecords {
			return nil, nil, fmt.Errorf("%w: more than %d after CNAME expansion", ErrTooManyRecords, r.maxRecords)
		}
	}
	return result, seen, nil
}

// maxZoneNameLength is the longest DNS name, in presentation form without
// the trailing dot.
const maxZoneNameLength = 253

// ValidateZoneName checks a normalized zone name (see NormalizeName).
func ValidateZoneName(name string) error {
	if name == "" {
		return fmt.Errorf("zone_name is required")
	}
	if _, ok := dns.IsDomainName(name); !ok || len(name) > maxZoneNameLength ||
		strings.ContainsAny(name, " /\\@*") {
		return fmt.Errorf("zone_name %q is not a valid DNS name", name)
	}
	return nil
}
