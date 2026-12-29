package identity

import (
	"net/netip"
	"strings"
	"time"
)

// A host's addresses are provenance. A listener, however, may expose
// different applications on two interfaces of the same host.
func subjectKey(s Subject) Subject {
	if s.Port == 0 {
		s.Address, s.Transport, s.VirtualHost = "", "", ""
		return s
	}
	s.Address = addressKey(s.Address)
	s.Transport = strings.ToLower(s.Transport)
	s.VirtualHost = strings.TrimSuffix(strings.ToLower(s.VirtualHost), ".")
	return s
}

func addressKey(address string) string {
	if ip, err := netip.ParseAddr(address); err == nil {
		return ip.Unmap().String()
	}
	return address
}

// Key returns the one form in which subjects are compared.
func (s Subject) Key() Subject { return subjectKey(s) }

const defaultMaxAge = 30 * 24 * time.Hour

// ObservationWindow is how long a report can contribute an accepted product.
func (p Policy) ObservationWindow() time.Duration {
	if p.ObservationMaxAge <= 0 {
		return defaultMaxAge
	}
	return p.ObservationMaxAge
}
