package devicetype

import (
	"slices"
	"strconv"
	"strings"
)

// PlatformHint describes services observed at an address, never cluster membership.
type PlatformHint struct {
	Name          string   `json:"name" validate:"required"`
	Role          string   `json:"role,omitempty"`
	Evidence      []string `json:"evidence" validate:"required"`
	SharedAddress bool     `json:"shared_address,omitempty"`
}

// PlatformCertificate contains only the fields used to compare the current
// certificate to the local catalog. It does not assert trust in the issuer.
type PlatformCertificate struct {
	Port    string
	Subject string
	SANs    []string
}

// Require all names on one leaf. Prefer DNS SANs, with the legacy CN
// supplying at most one of the required names.
func certificateEvidence(certs []PlatformCertificate, port string, names []string) []string {
	for _, cert := range certs {
		if cert.Port != port {
			continue
		}
		var evidence []string
		for _, name := range names {
			matches := func(v string) bool { return strings.EqualFold(strings.TrimSuffix(v, "."), name) }
			switch {
			case slices.ContainsFunc(cert.SANs, matches):
				evidence = append(evidence, "TLS SAN "+name)
			case matches(cert.Subject):
				evidence = append(evidence, "TLS CN "+name)
			}
		}
		if len(evidence) == len(names) {
			return evidence
		}
	}
	return nil
}

// OSCertificateRule requires an open TCP listener and all names on one certificate.
type OSCertificateRule struct {
	Product string
	Port    int
	Names   []string
}

// OSCertificates returns detached copies for inventory queries and product details.
func OSCertificates() []OSCertificateRule {
	var out []OSCertificateRule
	for _, r := range rules.Platforms {
		if r.OSProduct != "" {
			port, _ := strconv.Atoi(strings.TrimSuffix(r.Ports[0], "/tcp")) // validated at load
			out = append(out, OSCertificateRule{Product: r.OSProduct, Port: port, Names: slices.Clone(r.Certificate)})
		}
	}
	return out
}

// CertificateOS requires every DNS SAN on the same leaf. A common name can
// support a platform hint but does not identify the node's OS.
func CertificateOS(port Port, sans []string) string {
	cert := PlatformCertificate{Port: portKey(port), SANs: sans}
	for _, r := range rules.Platforms {
		if r.OSProduct != "" && len(certificateEvidence([]PlatformCertificate{cert}, r.Ports[0], r.Certificate)) > 0 {
			return r.OSProduct
		}
	}
	return ""
}

// PlatformHints evaluates catalog rules independently of device and OS overrides.
func PlatformHints(s HardwareSignals, certs []PlatformCertificate) []PlatformHint {
	if s.Vacated || len(s.OpenPorts) == 0 {
		return nil
	}
	var hints []PlatformHint
	matched := map[string]bool{}
	for _, r := range rules.Platforms {
		if matched[r.Name] || (r.OSFamily != "" && !strings.EqualFold(strings.TrimSpace(s.OSFamily), r.OSFamily)) {
			continue
		}
		if slices.ContainsFunc(r.Ports, func(p string) bool { return !slices.Contains(s.OpenPorts, p) }) {
			continue
		}
		evidence := slices.Clone(r.Ports)
		if r.Certificate != nil {
			names := certificateEvidence(certs, r.Ports[0], r.Certificate)
			if len(names) == 0 {
				continue
			}
			evidence = append(evidence, names...)
		}
		if r.OSFamily != "" {
			evidence = append(evidence, r.OSFamily)
		}
		hints = append(hints, PlatformHint{Name: r.Name, Role: r.Role,
			Evidence: evidence, SharedAddress: s.VIP || s.SharedMAC})
		matched[r.Name] = true
	}
	return hints
}
