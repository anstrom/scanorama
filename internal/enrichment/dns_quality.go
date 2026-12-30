package enrichment

import (
	"strings"

	"github.com/anstrom/scanorama/internal/hostname"
)

// DNSNameIsUsable applies the same name check as scan planning.
func DNSNameIsUsable(name string) bool { return hostname.DNSNameIsUsable(name) }

// mdnsDomain is the mDNS pseudo-domain (RFC 6762): link-local names, not
// part of any DNS zone.
const mdnsDomain = "local"

// StripMDNSSuffix drops the .local pseudo-domain from an mDNS-style name, a
// single label followed by .local: "scanorama.local" becomes "scanorama".
// The label is the name; .local only says it was resolved over multicast.
// Longer names ending in .local, such as "host.corp.local", are usually
// unicast DNS names in an Active Directory domain and are returned as is.
func StripMDNSSuffix(name string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(name), ".")
	label, domain, ok := strings.Cut(trimmed, ".")
	if !ok || label == "" || !strings.EqualFold(domain, mdnsDomain) {
		return name
	}
	return label
}
