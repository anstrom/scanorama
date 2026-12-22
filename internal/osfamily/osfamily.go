// Package osfamily defines the normalized OS families stored in
// hosts.os_family and maps nmap's osclass attributes and free-form family
// names onto them. It imports only the standard library so the scanner, the
// db layer and services can share one mapping.
package osfamily

import (
	"slices"
	"strings"
)

// OS families stored in hosts.os_family. nmap's osfamily attribute mixes
// operating systems ("Linux", "Windows") with product lines ("2-Series",
// "Xbox 360", "VM Server"), so it is normalized to this small set before it
// is stored. Migration 052_normalize_os_family.sql applies the same mapping
// to rows stored before normalization; keep the two in step.
const (
	Linux    = "Linux"
	Windows  = "Windows"
	MacOS    = "macOS"
	IOS      = "iOS"
	Android  = "Android"
	BSD      = "BSD"
	Embedded = "Embedded"
	Other    = "Other"
)

// nmapTypeGeneralPurpose is the nmap osclass type of full operating systems;
// every other type (router, printer, media device, ...) is an appliance.
const nmapTypeGeneralPurpose = "general purpose"

// aliases maps lower-cased family names, nmap's and the normalized ones, to a
// normalized family.
var aliases = map[string]string{
	"linux":         Linux,
	"windows":       Windows,
	"mac os x":      MacOS,
	"macos":         MacOS,
	"os x":          MacOS,
	"ios":           IOS,
	"ipados":        IOS,
	"android":       Android,
	"bsd":           BSD,
	"freebsd":       BSD,
	"openbsd":       BSD,
	"netbsd":        BSD,
	"dragonfly bsd": BSD,
	"embedded":      Embedded,
	"other":         Other,
	// General-purpose operating systems outside the named families.
	"solaris":   Other,
	"sunos":     Other,
	"aix":       Other,
	"hp-ux":     Other,
	"openvms":   Other,
	"irix":      Other,
	"chrome os": Other,
	"haiku":     Other,
}

// FromNmap maps an nmap osclass to a normalized family. vendor, family and
// osType are the osclass attributes; osName is the osmatch name, used when
// the family is a product line ("VM Server" for "Oracle VM Server 3.4.2
// (Linux 4.1)"). Returns "" when nothing is known.
func FromNmap(vendor, family, osType, osName string) string {
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam == "" && strings.TrimSpace(osName) == "" {
		return ""
	}
	if norm, ok := aliases[fam]; ok {
		// nmap reports Cisco IOS with the same family as Apple's iOS.
		if norm == IOS && strings.EqualFold(strings.TrimSpace(vendor), "cisco") {
			return Embedded
		}
		return norm
	}
	name := strings.ToLower(osName)
	switch {
	case strings.Contains(name, "linux"):
		return Linux
	case strings.Contains(name, "windows"):
		return Windows
	case strings.EqualFold(strings.TrimSpace(osType), nmapTypeGeneralPurpose):
		return Other
	default:
		return Embedded
	}
}

// Canonical maps a family name written by a user or stored before
// normalization ("FreeBSD", "Mac OS X", "linux") to its normalized family.
// Names it does not know are returned trimmed but otherwise unchanged, so a
// filter on them still matches exactly.
func Canonical(name string) string {
	name = strings.TrimSpace(name)
	if norm, ok := aliases[strings.ToLower(name)]; ok {
		return norm
	}
	return name
}

// families lists the normalized families in display order.
var families = []string{Linux, Windows, MacOS, IOS, Android, BSD, Embedded, Other}

// Families returns the normalized OS families, the values a user may pick
// for a manual OS.
func Families() []string {
	return append([]string(nil), families...)
}

// Known returns the normalized family name denotes, and whether it is one
// of Families: "FreeBSD" gives "BSD", true; "Plan 9" gives "Plan 9", false.
func Known(name string) (string, bool) {
	c := Canonical(name)
	for _, f := range families {
		if c == f {
			return f, true
		}
	}
	return c, false
}

// Spellings returns, lower-cased and sorted, every name that denotes the same
// family as name: "macOS" gives "mac os x", "macos" and "os x". A name it does
// not know gives only itself. Queries use it to match families stored before
// normalization.
func Spellings(name string) []string {
	canonical := Canonical(name)
	spellings := []string{}
	for alias, family := range aliases {
		if family == canonical {
			spellings = append(spellings, alias)
		}
	}
	if len(spellings) == 0 {
		return []string{strings.ToLower(canonical)}
	}
	slices.Sort(spellings)
	return spellings
}

// Equal reports whether two family names denote the same normalized family.
func Equal(a, b string) bool {
	return strings.EqualFold(Canonical(a), Canonical(b))
}
