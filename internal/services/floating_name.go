package services

import (
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Only forward records for the address count. Never manufacture a wildcard.
func floatingName(in IdentityInputs) string {
	var parent string
	wildcards := make(map[string]string)
	count := 0
	for _, candidate := range dnsZoneCandidates(in) {
		if !candidate.Usable {
			continue
		}
		name := strings.ToLower(candidate.Name)
		if domain, ok := strings.CutPrefix(name, "*."); ok {
			wildcards[domain] = candidate.Name
			name = domain
		}
		if count == 0 {
			parent = name
		}
		count++
		for name != parent && !strings.HasSuffix(name, "."+parent) {
			_, rest, ok := strings.Cut(parent, ".")
			if !ok {
				return ""
			}
			parent = rest
		}
	}
	if wildcard := wildcards[parent]; wildcard != "" {
		return wildcard
	}
	if count < 2 {
		return ""
	}
	if suffix, _ := publicsuffix.PublicSuffix(parent); suffix == parent {
		return ""
	}
	return parent
}
