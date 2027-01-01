// Package services contains the scanorama application-layer orchestration.
// This file holds the host-identity resolver: given a snapshot of every
// name-like signal observed for a host, it picks one canonical display
// name and enumerates all the alternatives for the Identity tab.
package services

import (
	"net"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
)

// Source identifies where a host name candidate came from.
type Source string

// Known identity sources. SourceIP is the final fallback when nothing else
// produced a usable name.
const (
	SourceCustom Source = "custom"
	// SourceManual is a hostname a user typed. Like SourceCustom it ranks by a
	// fixed rule and is no entry of the rank order.
	SourceManual Source = db.HostnameSourceManual
	SourceMDNS   Source = "mdns"
	SourceSNMP   Source = "snmp"
	// SourceDNSZone is a forward A/AAAA/CNAME record synced from a
	// configured DNS zone whose address belongs to the host.
	SourceDNSZone Source = "dns_zone"
	SourcePTR     Source = db.HostnameSourcePTR
	SourceCert    Source = "cert"
	// SourceHostname is a stored hostname without a recorded source: a scan
	// target's name, or a hostname from before the source was recorded. It
	// ranks below the rank order, by a fixed rule.
	SourceHostname Source = "hostname"
	SourceCast     Source = capability.CastInfo
	SourceAirPlay  Source = capability.AirPlayInfo
	SourceIP       Source = "ip"
	SourceDNS      Source = "dns"
)

// DefaultIdentityRankOrder matches the seeded identity.rank_order setting
// (migrations 027, 068 and 070). IdentityRanking.Order gives the saved order
// and falls back to this one.
//
// A certificate name that DNS resolves to the host comes first: the host
// serves it and DNS points it at the host, which settles the name without
// a synced zone or mDNS.
//
// Don't take &DefaultIdentityRankOrder — it's meant to be copied or ranged
// over, not mutated.
var DefaultIdentityRankOrder = []string{
	string(SourceCert), string(SourceMDNS), string(SourceSNMP), string(SourceDNSZone), string(SourcePTR),
}

const (
	maxSNMPSysNameLen = 253
	minPrintableASCII = 0x20
	maxPrintableASCII = 0x7E

	confidenceCustom   = 1.0
	confidenceManual   = 0.98
	confidenceCert     = 0.95
	confidenceMDNS     = 0.9
	confidenceSNMP     = 0.8
	confidenceDNSZone  = 0.7
	confidencePTR      = 0.6
	confidenceHostname = 0.5
	confidenceIP       = 0.0

	maxDNSNameLen  = 253
	maxDNSLabelLen = 63

	sysNameTooLong      = "sys_name too long"
	sysNameNonPrintable = "sys_name contains non-printable characters"
)

// IdentityResolution is the single winning display name for a host.
type IdentityResolution struct {
	Name       string
	Source     Source
	Confidence float64
}

// NameCandidate is one row of the Identity tab table. Unusable candidates
// are still included so the UI can show users why a given value was not
// promoted.
type NameCandidate struct {
	Name            string
	Source          Source
	Usable          bool
	NotUsableReason string
	ObservedAt      time.Time
}

// PTRObservation is a single PTR record with its observation timestamp.
type PTRObservation struct {
	Name       string
	ObservedAt time.Time
}

// CertSubject is a TLS cert CN or SAN entry with pre-computed reverse-match
// information. ForwardMatchesIP is true when a forward A/AAAA lookup of
// Name resolves back to the host's IP — the only case where the cert
// identity can be trusted as the host's identity. Checked is false when the
// name has not been looked up yet.
type CertSubject struct {
	Name             string
	Kind             string // "cn" or "san"
	ObservedAt       time.Time
	ForwardMatchesIP bool
	Checked          bool
}

// DNSZoneObservation is a forward record synced from a DNS zone whose
// address belongs to the host: an A/AAAA record naming it, or a CNAME whose
// chain ends at it. Other record types are ignored by the resolver.
type DNSZoneObservation struct {
	FQDN       string
	RecordType string
	ZoneName   string
	ObservedAt time.Time
}

// IdentityInputs is the complete input to the resolver. Callers assemble
// it by querying the DB (and for cert subjects, forward-resolving CN/SAN
// values to compare against the host IP) before invoking ResolveDisplayName
// or ListNameCandidates.
type IdentityInputs struct {
	Floating  bool
	IPAddress string

	CustomName *string

	// Hostname is the stored hostname (hosts.hostname) and HostnameSource its
	// recorded source, empty when that is not known.
	Hostname       *string
	HostnameSource Source
	HostnameSeenAt time.Time

	MDNSName           *string
	MDNSSeenAt         time.Time
	DeviceReportedName db.DeviceReportedName

	SNMPSysName *string
	SNMPSeenAt  time.Time

	DNSZoneRecords []DNSZoneObservation
	PTRRecords     []PTRObservation
	CertSubjects   []CertSubject
}

// ResolveDisplayName picks the winning display name by walking rankOrder
// (for example ["mdns","snmp","dns_zone","ptr","cert"]) and returning the first usable
// candidate from each source. A non-empty CustomName always wins, and a
// hand-typed hostname comes next: scans and enrichment do not overwrite it, so
// it also outranks the names they find. After rankOrder come a hostname without
// a recorded source and, as the last resort, the host IP. Unknown source names
// in rankOrder are silently skipped so operator-edited config can't crash the
// resolver.
func ResolveDisplayName(in IdentityInputs, rankOrder []string) IdentityResolution {
	if name, ok := trimmedCustomName(in.CustomName); ok {
		return IdentityResolution{Name: name, Source: SourceCustom, Confidence: confidenceCustom}
	}

	if in.Floating && pickFirstUsable(candidatesFrom(in, SourceManual)) == nil {
		if name := floatingName(in); name != "" {
			return IdentityResolution{Name: name, Source: SourceDNSZone, Confidence: confidenceFor(SourceDNSZone)}
		}
	}

	for _, source := range rankedSources(rankOrder) {
		c := pickFirstUsable(candidatesFrom(in, source))
		if c == nil {
			continue
		}
		return IdentityResolution{Name: c.Name, Source: c.Source, Confidence: confidenceFor(c.Source)}
	}

	return IdentityResolution{Name: in.IPAddress, Source: SourceIP, Confidence: confidenceIP}
}

// rankedSources returns the sources in the order they are tried. manual and
// hostname rank by the fixed rules of ResolveDisplayName, not by rankOrder.
func rankedSources(rankOrder []string) []Source {
	fallback := []Source{SourceCast, SourceAirPlay, SourceHostname}
	sources := make([]Source, 0, len(rankOrder)+len(fallback)+1)
	sources = append(sources, SourceManual)
	for _, name := range rankOrder {
		if s := Source(name); s != SourceManual && s != SourceHostname && s != SourceCast && s != SourceAirPlay {
			sources = append(sources, s)
		}
	}
	return append(sources, fallback...)
}

// ListNameCandidates enumerates every name candidate for a host, usable or
// not, in the order ResolveDisplayName tries them (manual, the sources in
// rankOrder, hostname), with unusable certificate names last: a certificate can
// carry many names that do not resolve to the host. CustomName is
// intentionally excluded — the API surfaces it as its own field because the
// UI renders it in a separate input, not in the candidate table.
func ListNameCandidates(in IdentityInputs, rankOrder []string) []NameCandidate {
	// Upper-bound: at most one row each from mdns, snmp and the hostname, plus
	// one per zone record, PTR record and cert subject.
	upperBound := 3 + len(in.DNSZoneRecords) + len(in.PTRRecords) + len(in.CertSubjects)
	out := make([]NameCandidate, 0, upperBound)
	var unusableCerts []NameCandidate
	for _, source := range rankedSources(rankOrder) {
		for _, c := range candidatesFrom(in, source) {
			if source == SourceCert && !c.Usable {
				unusableCerts = append(unusableCerts, c)
				continue
			}
			out = append(out, c)
		}
	}
	return append(out, unusableCerts...)
}

func confidenceFor(s Source) float64 {
	switch s {
	case SourceCustom:
		return confidenceCustom
	case SourceManual:
		return confidenceManual
	case SourceMDNS, SourceCast, SourceAirPlay:
		return confidenceMDNS
	case SourceSNMP:
		return confidenceSNMP
	case SourceDNSZone:
		return confidenceDNSZone
	case SourcePTR:
		return confidencePTR
	case SourceCert:
		return confidenceCert
	case SourceHostname:
		return confidenceHostname
	case SourceIP:
		return confidenceIP
	}
	return confidenceIP
}

func pickFirstUsable(cs []NameCandidate) *NameCandidate {
	for i := range cs {
		if cs[i].Usable {
			return &cs[i]
		}
	}
	return nil
}

// candidatesFrom returns the names source gives the host, with the stored
// hostname among them when it came from source.
func candidatesFrom(in IdentityInputs, source Source) []NameCandidate {
	return withHostname(&in, source, observedFrom(in, source))
}

func observedFrom(in IdentityInputs, source Source) []NameCandidate {
	switch source {
	case SourceMDNS:
		return mdnsCandidates(in)
	case SourceCast, SourceAirPlay:
		name := in.DeviceReportedName
		if in.Floating || name.Name == "" || name.Source != string(source) {
			return nil
		}
		if slices.ContainsFunc(mdnsCandidates(in), func(c NameCandidate) bool {
			return c.Usable && nameKey(c.Name) == nameKey(name.Name)
		}) {
			return nil
		}
		return []NameCandidate{{Name: name.Name, Source: source, Usable: true, ObservedAt: name.ObservedAt}}
	case SourceSNMP:
		return snmpCandidates(in)
	case SourceDNSZone:
		return dnsZoneCandidates(in)
	case SourcePTR:
		return ptrCandidates(in)
	case SourceCert:
		return certCandidates(in)
	case SourceCustom, SourceManual, SourceHostname, SourceIP:
		// Not enumerable through the auto-candidate path; withHostname adds
		// the hostname.
		return nil
	}
	return nil
}

func trimmedCustomName(p *string) (string, bool) {
	if p == nil {
		return "", false
	}
	name := strings.TrimSpace(*p)
	if name == "" {
		return "", false
	}
	return name, true
}

func mdnsCandidates(in IdentityInputs) []NameCandidate {
	if in.MDNSName == nil {
		return nil
	}
	name := strings.TrimSpace(*in.MDNSName)
	if name == "" {
		return nil
	}
	return []NameCandidate{mdnsCandidate(name, in.MDNSSeenAt)}
}

func mdnsCandidate(name string, seenAt time.Time) NameCandidate {
	usable := strings.HasSuffix(strings.ToLower(name), ".local")
	c := NameCandidate{Name: name, Source: SourceMDNS, Usable: usable, ObservedAt: seenAt}
	if usable {
		// .local is the mDNS pseudo-domain, not part of the name.
		c.Name = enrichment.StripMDNSSuffix(name)
	} else {
		c.NotUsableReason = "mDNS name does not end in .local"
	}
	return c
}

func snmpCandidates(in IdentityInputs) []NameCandidate {
	if in.SNMPSysName == nil {
		return nil
	}
	name := strings.TrimSpace(*in.SNMPSysName)
	if name == "" {
		return nil
	}
	return []NameCandidate{snmpCandidate(name, in.SNMPSeenAt)}
}

func snmpCandidate(name string, seenAt time.Time) NameCandidate {
	usable, reason := validateSNMPSysName(name)
	c := NameCandidate{Name: name, Source: SourceSNMP, Usable: usable, ObservedAt: seenAt}
	if !usable {
		c.NotUsableReason = reason
	}
	return c
}

func validateSNMPSysName(name string) (usable bool, reason string) {
	if len(name) > maxSNMPSysNameLen {
		return false, sysNameTooLong
	}
	for _, r := range name {
		if r < minPrintableASCII || r > maxPrintableASCII {
			return false, sysNameNonPrintable
		}
	}
	return true, ""
}

// Forward record types a zone name candidate can come from.
const (
	dnsZoneTypeA     = "A"
	dnsZoneTypeAAAA  = "AAAA"
	dnsZoneTypeCNAME = "CNAME"
)

// dnsZoneTypeRank orders a host's zone names: address records name the host
// itself, so they come before CNAME aliases, which usually name a service
// running on it. Types missing from the map are not name candidates.
var dnsZoneTypeRank = map[string]int{dnsZoneTypeA: 0, dnsZoneTypeAAAA: 0, dnsZoneTypeCNAME: 1}

// dnsZoneCandidates returns one candidate per distinct forward name (case
// ignored) among the host's zone records: A/AAAA names first, then CNAME
// aliases, each group in name order. A name with both an address record and
// a CNAME is listed once, as the address record.
func dnsZoneCandidates(in IdentityInputs) []NameCandidate {
	if len(in.DNSZoneRecords) == 0 {
		return nil
	}
	type entry struct {
		obs  DNSZoneObservation
		name string
		rank int
	}
	byName := make(map[string]entry, len(in.DNSZoneRecords))
	for _, r := range in.DNSZoneRecords {
		rank, ok := dnsZoneTypeRank[strings.ToUpper(r.RecordType)]
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimSpace(r.FQDN), ".")
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if prev, seen := byName[key]; seen && prev.rank <= rank {
			continue
		}
		byName[key] = entry{obs: r, name: name, rank: rank}
	}

	entries := make([]entry, 0, len(byName))
	for _, e := range byName {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].rank != entries[j].rank {
			return entries[i].rank < entries[j].rank
		}
		return strings.ToLower(entries[i].name) < strings.ToLower(entries[j].name)
	})

	out := make([]NameCandidate, 0, len(entries))
	for _, e := range entries {
		usable, reason := validateDNSZoneName(e.name)
		if in.Floating && strings.HasPrefix(e.name, "*.") {
			usable, reason = validateDNSZoneName(e.name[2:])
		}
		out = append(out, NameCandidate{
			Name: e.name, Source: SourceDNSZone, Usable: usable, NotUsableReason: reason,
			ObservedAt: e.obs.ObservedAt,
		})
	}
	return out
}

// validateDNSZoneName checks a forward zone name. Unlike PTR names, which
// ISPs and DHCP servers generate, a zone's forward names are written by the
// zone's operator, so only names that cannot be a hostname are rejected:
// wildcards, IP literals and malformed names.
func validateDNSZoneName(name string) (usable bool, reason string) {
	if strings.HasPrefix(name, "*.") || name == "*" {
		return false, "wildcard DNS record"
	}
	if net.ParseIP(name) != nil {
		return false, "name is an IP address"
	}
	if len(name) > maxDNSNameLen {
		return false, "DNS name too long"
	}
	for _, label := range strings.Split(name, ".") {
		if !validDNSLabel(label) {
			return false, "invalid DNS name"
		}
	}
	return true, ""
}

// validDNSLabel accepts a hostname label: 1-63 letters, digits, hyphens and
// underscores, not starting or ending with a hyphen.
func validDNSLabel(label string) bool {
	if label == "" || len(label) > maxDNSLabelLen {
		return false
	}
	if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
		return false
	}
	for _, r := range label {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func ptrCandidates(in IdentityInputs) []NameCandidate {
	if len(in.PTRRecords) == 0 {
		return nil
	}
	out := make([]NameCandidate, 0, len(in.PTRRecords))
	for _, r := range in.PTRRecords {
		if name := strings.TrimSpace(r.Name); name != "" {
			out = append(out, ptrCandidate(name, r.ObservedAt))
		}
	}
	return out
}

func ptrCandidate(name string, seenAt time.Time) NameCandidate {
	usable := enrichment.DNSNameIsUsable(name)
	c := NameCandidate{Name: enrichment.StripMDNSSuffix(name), Source: SourcePTR, Usable: usable, ObservedAt: seenAt}
	if !usable {
		c.NotUsableReason = "filtered: unusable PTR pattern"
	}
	return c
}

func certCandidates(in IdentityInputs) []NameCandidate {
	if len(in.CertSubjects) == 0 {
		return nil
	}
	out := make([]NameCandidate, 0, len(in.CertSubjects))
	for _, s := range in.CertSubjects {
		usable := s.ForwardMatchesIP && enrichment.DNSNameIsUsable(s.Name)
		c := NameCandidate{Name: s.Name, Source: SourceCert, Usable: usable, ObservedAt: s.ObservedAt}
		switch {
		case usable:
		case s.ForwardMatchesIP:
			c.NotUsableReason = "filtered: generated DNS name pattern"
		case !enrichment.CertNameIsLookupable(s.Name):
			c.NotUsableReason = "not a DNS host name"
		case s.Checked:
			c.NotUsableReason = "does not resolve to the host's address"
		default:
			c.NotUsableReason = "not looked up in DNS yet"
		}
		out = append(out, c)
	}
	return out
}
