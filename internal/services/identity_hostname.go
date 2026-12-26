package services

import (
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/enrichment"
)

// hostnameSource is the source the stored hostname is offered under. One
// without a recorded source is SourceHostname, not SourcePTR: a user may have
// typed it before the source was recorded.
func (in *IdentityInputs) hostnameSource() Source {
	switch in.HostnameSource {
	case SourceManual, SourcePTR, SourceMDNS, SourceSNMP, SourceCert:
		return in.HostnameSource
	default:
		return SourceHostname
	}
}

// withHostname adds the stored hostname to own, the names its own source gives
// the host. A name in own is not repeated. A new one comes after them, except
// among PTR records: the hostname follows the PTR record and a scan can update
// it before enrichment stores the new record.
//
// Of several stored PTR records, the one with the hostname comes first. That
// also holds for a hostname without a recorded source, which is then not
// listed separately.
func withHostname(in *IdentityInputs, source Source, own []NameCandidate) []NameCandidate {
	if in.Hostname == nil || strings.TrimSpace(*in.Hostname) == "" {
		return own
	}
	from := in.hostnameSource()
	if from != source && (from != SourceHostname || source != SourcePTR) {
		return own
	}

	key := nameKey(*in.Hostname)
	at := slices.IndexFunc(own, func(c NameCandidate) bool { return nameKey(c.Name) == key })
	switch {
	case at >= 0 && source == SourcePTR:
		out := append(make([]NameCandidate, 0, len(own)), own[at])
		return append(append(out, own[:at]...), own[at+1:]...)
	case at >= 0 || from != source:
		return own
	case source == SourceHostname && in.hasPTRRecord(key):
		return own
	case source == SourcePTR:
		return append([]NameCandidate{hostnameCandidate(in)}, own...)
	default:
		return append(own, hostnameCandidate(in))
	}
}

// hostnameCandidate is the stored hostname as a candidate. A hand-typed one is
// taken as typed; any other must pass the checks of its source. A certificate
// name counts only when DNS resolves it to the host, and such names are in
// CertSubjects, so one that is not is unusable.
func hostnameCandidate(in *IdentityInputs) NameCandidate {
	name := strings.TrimSpace(*in.Hostname)
	source := in.hostnameSource()
	c := NameCandidate{Name: name, Source: source, ObservedAt: in.HostnameSeenAt}
	switch source {
	case SourceManual:
		c.Usable = true
	case SourceCert:
		c.NotUsableReason = "not a name of the host's certificates"
	case SourceMDNS:
		return mdnsCandidate(name, in.HostnameSeenAt)
	case SourceSNMP:
		return snmpCandidate(name, in.HostnameSeenAt)
	case SourcePTR:
		return ptrCandidate(name, in.HostnameSeenAt)
	default:
		c.Name = enrichment.StripMDNSSuffix(name)
		if c.Usable = enrichment.DNSNameIsUsable(name); !c.Usable {
			c.NotUsableReason = "filtered: generated DNS name pattern"
		}
	}
	return c
}

func (in *IdentityInputs) hasPTRRecord(key string) bool {
	return slices.ContainsFunc(in.PTRRecords, func(r PTRObservation) bool { return nameKey(r.Name) == key })
}

// nameKey is equal for spellings of one name: case, a trailing dot and the
// .local of an mDNS name do not matter.
func nameKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(enrichment.StripMDNSSuffix(strings.TrimSpace(name)), "."))
}
