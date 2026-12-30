package identity

import (
	"regexp"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

const dottedRelease = `\d{1,3}(?:\.\d{1,5}){1,3}`
const routerOSProduct = "routeros" //nolint:misspell // catalog ID for MikroTik RouterOS

var (
	// A standalone system name may include a public version. Never turn an
	// arbitrary sysDescr, kernel build or package revision into a release.
	systemRelease = regexp.MustCompile(`^(.+?) (?:[Vv]ersion |v)?(` + dottedRelease + `)(?: LTS)?$`)
	debianMajor   = regexp.MustCompile(`^Debian(?: GNU/Linux)? (\d{1,2})$`)
	ciscoRelease  = regexp.MustCompile(
		`^Cisco IOS Software, [^\r\n]+?, Version ([0-9]{1,2}\.[0-9]{1,2}(?:\([0-9]{1,3}[a-z]?\)[A-Z0-9]{0,5})?)(?:,|$)`)
	routerBoard    = regexp.MustCompile(`^RouterOS (?:RB|CCR|CRS)[A-Za-z0-9+-]+$`)
	apFirmware     = regexp.MustCompile(`^BZ\.[A-Za-z0-9_-]+\.v([0-9]{1,2}\.[0-9]{1,3}\.[0-9]{1,3})(?:\.[0-9]+)*$`)
	laserJet       = regexp.MustCompile(`^HP Color LaserJet Pro MFP 430[123](?:fd[wn]|dw)?$`)
	printerRelease = regexp.MustCompile(`^` + dottedRelease + `$`)
)

// SystemDescription reads the system's own SNMP description. Rules for
// endpoint software (including the distribution of a package) stay separate.
func (c *Catalog) SystemDescription(description string) (Target, Release) {
	text := strings.TrimSpace(description)
	if match := ciscoRelease.FindStringSubmatch(text); match != nil {
		return c.systemRelease("cisco-ios", match[1])
	}
	if routerBoard.MatchString(text) {
		return c.systemRelease(routerOSProduct, "")
	}
	if match := debianMajor.FindStringSubmatch(text); match != nil {
		return c.systemRelease("debian", match[1])
	}
	var version string
	if match := systemRelease.FindStringSubmatch(text); match != nil {
		text, version = match[1], match[2]
	}
	return c.systemRelease(c.OSTarget(text).ProductID, version)
}

// ReplyOS reads a version only when the same reply identifies its system.
// A console can return a component's firmware, and a printer can list
// several components. Neither is a version of the host.
func (c *Catalog) ReplyOS(reply structured.Reply) (Target, Release) {
	fields := reply.Fields
	switch reply.Source {
	case mdnsServiceSource:
		if fields["type"] == "_shelly._tcp" && capability.MDNSVersionKey(fields["type"], fields["ver"]) == "ver" {
			return c.systemRelease("shelly-firmware", fields["ver"])
		}
	case "ubiquiti.discovery":
		firmware := fields["component_firmware"]
		if fields["platform"] == "BZ" {
			if match := apFirmware.FindStringSubmatch(firmware); match != nil {
				return c.systemRelease("unifi-ap-firmware", match[1])
			}
		}
		if match := systemRelease.FindStringSubmatch(firmware); len(match) > 1 && match[1] == "UniFi OS" {
			return c.systemRelease("unifi-os", match[2])
		}
	case "hp.printer":
		if laserJet.MatchString(fields["model"]) && printerRelease.MatchString(fields["firmware"]) {
			return c.systemRelease("hp-laserjet-pro-4300-firmware", fields["firmware"])
		}
	}
	return Target{}, Release{}
}

func (c *Catalog) systemRelease(id, version string) (Target, Release) {
	p := c.byID[id]
	if p == nil || p.Kind != productcatalog.OS {
		return Target{}, Release{}
	}
	release := Release{Version: version}
	if p.OSPlatform != productcatalog.Firmware {
		release.Family = p.OSPlatform
	}
	return Target{ProductID: id}, release
}
