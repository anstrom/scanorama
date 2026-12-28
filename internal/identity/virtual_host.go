package identity

import (
	"regexp"
	"strings"
)

var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// CanonicalVirtualHost gives the one form of equivalent virtual hosts, without
// case and final dot. It returns anything else than a DNS name unchanged, with ok
// false.
func CanonicalVirtualHost(name string) (canonical string, ok bool) {
	const maxDNSName = 253
	canonical = strings.TrimSuffix(name, ".")
	if len(canonical) > maxDNSName {
		return name, false
	}
	for label := range strings.SplitSeq(canonical, ".") {
		if !dnsLabel.MatchString(label) {
			return name, false
		}
	}
	return strings.ToLower(canonical), true
}
