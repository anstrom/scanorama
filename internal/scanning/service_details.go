package scanning

import (
	"slices"
	"strings"

	"github.com/Ullaakut/nmap/v4"

	"github.com/anstrom/scanorama/internal/identity"
)

// Keep details only from a service probe. A port-number guess is not a reply.
type nmapPortDetails struct {
	method string
	os     string
	cpes   []string
}

func nmapServiceDetails(service *nmap.Service, open bool) *nmapPortDetails {
	if service.Method == "" {
		return nil
	}
	details := &nmapPortDetails{method: service.Method}
	if !open || service.Method != "probed" {
		return details
	}
	os := identity.NmapExtraOS(service.ExtraInfo)
	const maxCPELength, maxCPEs = 255, 16
	var cpes []string
	for _, entry := range service.CPEs {
		cpe := string(entry)
		if len(cpe) <= maxCPELength && (strings.HasPrefix(cpe, "cpe:/o:") || strings.HasPrefix(cpe, "cpe:/a:")) &&
			strings.IndexFunc(cpe, func(r rune) bool { return r < '!' || r > '~' }) == -1 &&
			!slices.Contains(cpes, cpe) {
			cpes = append(cpes, cpe)
			if len(cpes) == maxCPEs {
				break
			}
		}
	}
	details.os, details.cpes = os, cpes
	return details
}

func (p *Port) serviceMethod() string {
	if p.nmapDetails == nil {
		return ""
	}
	return p.nmapDetails.method
}
