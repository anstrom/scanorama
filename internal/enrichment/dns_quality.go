package enrichment

import "github.com/anstrom/scanorama/internal/hostname"

// DNSNameIsUsable applies the same name check as scan planning.
func DNSNameIsUsable(name string) bool { return hostname.DNSNameIsUsable(name) }

// StripMDNSSuffix drops the .local suffix from a single-label mDNS name.
func StripMDNSSuffix(name string) string { return hostname.StripMDNSSuffix(name) }
