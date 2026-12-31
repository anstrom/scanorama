// Package osfamily defines the normalized OS families stored in
// hosts.os_family and maps nmap's osclass attributes and free-form family
// names onto them. It imports only the standard library so the scanner, the
// db layer and services can share one mapping.
package osfamily

import (
	"regexp"
	"slices"
	"strings"
)

// OS families stored in hosts.os_family. nmap's osfamily attribute mixes
// operating systems ("Linux", "Windows") with product lines ("2-Series",
// "Xbox 360", "VM Server"), so it is normalized to this small set before it
// is stored.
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
	"tvos":          IOS,
	"watchos":       IOS,
	"iphone os":     IOS,
	"android":       Android,
	"android tv":    Android,
	"bsd":           BSD,
	"freebsd":       BSD,
	"openbsd":       BSD,
	"netbsd":        BSD,
	"dragonfly bsd": BSD,
	"embedded":      Embedded,
	"other":         Other,
	"windows ce":    Embedded,
	"vxworks":       Embedded,
	"qnx":           Embedded,
	"threadx":       Embedded,
	"freertos":      Embedded,
	"ecos":          Embedded,
	"lwip":          Embedded,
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
		return Refine(norm, osName)
	}
	name := strings.ToLower(osName)
	switch {
	case strings.Contains(name, "linux"):
		return Refine(Linux, osName)
	case strings.Contains(name, "windows"):
		return Refine(Windows, osName)
	case strings.EqualFold(strings.TrimSpace(osType), nmapTypeGeneralPurpose):
		return Refine(Other, osName)
	default:
		return Embedded
	}
}

var (
	embeddedWindows = regexp.MustCompile(
		`^(microsoft )?windows (ce|embedded|xp embedded|7 embedded|8(\.1)? embedded)\b`)
	androidTV    = regexp.MustCompile(`^android tv\b`)
	realtimeName = regexp.MustCompile(`^(wind river )?(vxworks|qnx|threadx|freertos|ecos|lwip)\b`)
	systemPrefix = regexp.MustCompile(
		`^(microsoft |apple |wind river )?(windows|android|linux|macos|mac os x|ios|freebsd|` +
			`vxworks|qnx|threadx|freertos|ecos|lwip)\b`)
)

// Refine uses an explicit system name to narrow a generic family, including
// families normalized and stored by earlier scanners.
func Refine(family, name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	switch {
	case family == Windows && IsEmbeddedWindows(name):
		return Embedded
	case (family == Linux || family == Other) && namedSystem(name, androidTV):
		return Android
	case family == Other && namedSystem(name, realtimeName):
		return Embedded
	default:
		return family
	}
}

// IsEmbeddedWindows recognizes Windows CE and the embedded Windows editions.
func IsEmbeddedWindows(name string) bool {
	return namedSystem(strings.ToLower(strings.TrimSpace(name)), embeddedWindows)
}

// The last parenthesized part can describe the system of several devices
// listed as alternatives. Alternatives inside the system name are ambiguous.
func namedSystem(name string, pattern *regexp.Regexp) bool {
	if !strings.Contains(name, " or ") && pattern.MatchString(name) {
		return true
	}
	device, system := fingerprintSuffix(name)
	if strings.Contains(system, " or ") || !pattern.MatchString(system) {
		return false
	}
	if !strings.Contains(device, " or ") {
		return true
	}
	for alternative := range strings.SplitSeq(device, " or ") {
		_, other := fingerprintSuffix(alternative)
		if (systemPrefix.MatchString(alternative) && !pattern.MatchString(alternative)) ||
			(systemPrefix.MatchString(other) && !pattern.MatchString(other)) {
			return false
		}
	}
	return true
}

func fingerprintSuffix(name string) (label, system string) {
	start := strings.LastIndex(name, " (")
	if start < 0 || !strings.HasSuffix(name, ")") {
		return name, ""
	}
	return name[:start], strings.TrimPrefix(strings.TrimSpace(name[start+2:len(name)-1]), "runs ")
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
