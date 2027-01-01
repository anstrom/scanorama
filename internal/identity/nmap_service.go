package identity

import (
	"regexp"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// NmapExtraOS keeps the OS portion of service extra info. Probe matches can
// place usernames and workgroups in the same field, so match whole fields.
func NmapExtraOS(extra string) string {
	for field := range strings.SplitSeq(extra, ";") {
		name := strings.TrimSpace(field)
		if nmapExtraOSName.MatchString(name) {
			return strings.TrimPrefix(name, "on ")
		}
	}
	return ""
}

var nmapExtraOSName = regexp.MustCompile(
	`^(?:on )?(?:Ubuntu(?: Linux| \d{2}\.\d{2})?|Debian(?: (?:GNU/)?Linux| \d{1,2})?)$`)

var cpeVersion = regexp.MustCompile(`^\d[a-zA-Z0-9._+~-]{0,99}$`)

var nmapOSProducts = map[string]string{
	"canonical:ubuntu_linux": "ubuntu",
	"google:android":         "android",
	"debian:debian_linux":    "debian",
}

var nmapSoftwareProducts = map[string]string{
	"apache:http_server":    "apache-http-server",
	"igor_sysoev:nginx":     "nginx",
	"mariadb:mariadb":       "mariadb",
	"mysql:mysql":           "mysql",
	"openbsd:openssh":       "openbsd-openssh",
	"postgresql:postgresql": "postgresql",
	"redislabs:redis":       "redis",
}

// NmapCPEProduct interprets the reviewed CPE names from service matches. A
// kernel CPE does not name a distribution or supply its release number.
func (c *Catalog) NmapCPEProduct(cpe string) (productcatalog.Kind, Target, Release) {
	const versionAndRemainder = 6
	fields := strings.SplitN(cpe, ":", versionAndRemainder)
	if len(fields) < 4 || fields[0] != "cpe" {
		return "", Target{}, Release{}
	}
	key := fields[2] + ":" + fields[3]
	var version string
	if len(fields) > 4 && cpeVersion.MatchString(fields[4]) {
		version = fields[4]
	}
	switch fields[1] {
	case "/o":
		target, release := c.systemRelease(nmapOSProducts[key], version)
		return productcatalog.OS, target, release
	case "/a":
		id := nmapSoftwareProducts[key]
		if p := c.byID[id]; p != nil && p.Kind == productcatalog.Software {
			return p.Kind, Target{ProductID: id}, Release{Version: version}
		}
	}
	return "", Target{}, Release{}
}

// NmapServiceOS resolves the recognized portion of a service's extra text.
func (c *Catalog) NmapServiceOS(name string) (Target, Release) {
	if name == "Debian Linux" {
		name = "Debian"
	}
	return c.SystemDescription(name)
}
