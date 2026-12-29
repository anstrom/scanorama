package identity

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// NmapSource stores one detection per run. SMB discoveries used the same
// source, but are direct reports and carry no fingerprint.
const NmapSource = "host-os"

const smbSource = "smb"

const contikiFingerprint = "Contiki OS"

func (v *view) system() OSAnswer {
	answer := v.answer(subject{kind: productcatalog.OS, scope: HostScope()}).os()
	if v.host.ClusterAddress {
		return answer
	}
	answer.NmapGuess = v.guess
	answer.FingerprintAccepted = v.fullOS && answer.State == AnswerAccepted &&
		answer.Evidence != nil && answer.Evidence.Source == NmapSource
	return answer
}

// Filter after replacement so that a poor match still retires the previous
// scan. A rule matching the fingerprint itself is not independent evidence.
func (v *view) filterOSGuesses() {
	k := v.known(subject{kind: productcatalog.OS, scope: HostScope()})
	// Only a direct OS observation can displace a fingerprint. A rule
	// matching text from the same source still supplies just a suggestion.
	eligible := func(r *Report) bool {
		return v.fresh(r.ObservedAt) && !slices.ContainsFunc(k.rejections, func(d *OperatorDecision) bool {
			return d.Target.key() == r.Target.key()
		})
	}
	i := slices.IndexFunc(k.reports, func(r *Report) bool { return r.Guess != nil })
	if i < 0 {
		return
	}
	scan := k.reports[i]
	direct := slices.ContainsFunc(k.reports, func(r *Report) bool {
		return r.Guess == nil && r.Strength == StrengthObserved && r.Source != "inventory-import" && eligible(r) &&
			(r.Source != smbSource || !scan.Guess.ReplacesSMB(scan.ObservedAt, r.ObservedAt, r.Release.Family))
	})
	if direct || !eligible(scan) || !v.keepGuess(scan) {
		k.reports = slices.Delete(k.reports, i, i+1)
		return
	}
	k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool { return r.Source == smbSource && eligible(r) })
}

// ReplacesSMB lets a later exact fingerprint establish an OS change.
// An equally recent reply or a more specific name for the same OS wins.
func (g *ObservedItem) ReplacesSMB(at, smbAt time.Time, family string) bool {
	return at.After(smbAt) && g.Accuracy == 100 && g.PortEvidence() == devicetype.OSPortsOpenAndClosed &&
		!g.AmbiguousClasses && g.Family != "" && g.Family != osfamily.Embedded &&
		g.Family != osfamily.Other && g.Family != family &&
		!stackName.MatchString(g.Name) && !g.conflictingNames(g.Family)
}

var (
	stackName      = regexp.MustCompile(`(?i)\blwip\b`)
	kernelName     = regexp.MustCompile(`(?i)\b(linux|freebsd|netbsd|openbsd|windows)\b`)
	releaseSuffix  = regexp.MustCompile(` \d[0-9.xX-]*$`)
	desktopModel   = regexp.MustCompile(`(?i)\b(imac|mac(book|mini|pro|studio)?|workstation|laptop)\b`)
	applianceModel = regexp.MustCompile(`(?i)\b(printers?|access point|router|switch|nas|camera|washer|vacuum)\b`)
)

// A numeric release may be part of the match name instead of the class.
func (c *Catalog) versionedTarget(name string, target Target, release *Release) Target {
	if target.ProductID != "" {
		// A kernel class describes the appliance's base OS, not its firmware release.
		if (release.Family == osfamily.Linux || release.Family == osfamily.BSD) &&
			applianceFamily(target.ProductID, release.Family) {
			release.Version = ""
		}
		return target
	}
	if strings.Contains(name, " or ") || strings.Contains(name, " - ") {
		return target
	}
	short, _, _ := strings.Cut(name, " (")
	base := releaseSuffix.ReplaceAllString(short, "")
	version := strings.TrimSpace(strings.TrimPrefix(short, base))
	if strings.EqualFold(name, contikiFingerprint) {
		base = "Contiki"
	} else if version == "" {
		return target
	}
	known := c.OSTarget(strings.TrimPrefix(base, "Apple "))
	if known.ProductID == "" {
		return target
	}
	release.Version = version
	return known
}

func (v *view) guessQuality(g *ObservedItem) (usable, exact bool) {
	if g.Accuracy <= 0 || g.Accuracy > 100 {
		return false, false
	}
	return devicetype.OSMatchQuality(devicetype.Signals{
		OSAccuracy: g.Accuracy, OpenPorts: v.host.OpenPorts, HasClosedPort: v.host.HasClosedTCP,
		OSPortEvidence: g.PortEvidence(),
	})
}

// PortEvidence distinguishes scans missing a port from older scans that
// did not record the ports used to identify the OS.
func (g *ObservedItem) PortEvidence() devicetype.OSPortEvidence {
	switch {
	case g.OpenAndClosedTCP == nil:
		return devicetype.OSPortsNotRecorded
	case *g.OpenAndClosedTCP:
		return devicetype.OSPortsOpenAndClosed
	default:
		return devicetype.OSPortsMissing
	}
}

// keepGuess edits only the view's copy of a report. The original item is
// kept intact for inspection, including when no part of the match counts.
func (v *view) keepGuess(r *Report) bool {
	g := r.Guess
	usable, exact := v.guessQuality(g)
	family := r.Release.Family
	system, compatible := g.compatibleFamily(r.Target, family)
	if !usable || !compatible || g.AmbiguousClasses || stackName.MatchString(g.Name+" "+family) {
		return false
	}
	// A class stands on its own. A release we cannot parse costs only
	// the product and version, unless the text contradicts the class.
	if g.conflictingNames(system) || v.contradictsMobileOS(system) {
		return false
	}
	_, named := g.namedFamily()
	switch {
	case g.deviceMatch(system, r.Target):
		family = g.kernel(family)
	case exact && g.OpenAndClosedTCP != nil:
		v.fullOS = true
		if r.Target.ProductID == "" && !named {
			break
		}
		if family == osfamily.Linux && system == osfamily.Android {
			r.Release.Family = system
		}
		return true
	}
	r.Target, r.Release = Target{}, Release{Family: family}
	return family != ""
}

// Compare explicit family names, including alternatives and kernel notes.
// Unknown words, versions and release names say nothing about the class.
func (g *ObservedItem) conflictingNames(system string) bool {
	if system == "" || system == osfamily.Embedded || system == osfamily.Other {
		return false
	}
	name := strings.ReplaceAll(strings.ToLower(g.Name), "os x", "macos")
	for _, word := range strings.FieldsFunc(name, func(c rune) bool { return !unicode.IsLetter(c) }) {
		if f, known := osfamily.Known(word); known && f != osfamily.Other && f != osfamily.Embedded &&
			!compatibleKernel(system, f) {
			return true
		}
	}
	return false
}

// A device name can still establish a kernel. A pair of conflicting
// classes in an older observation has no normalized family.
func (g *ObservedItem) kernel(family string) string {
	if family == "" {
		return ""
	}
	for _, name := range kernelName.FindAllString(g.Name, -1) {
		f := osfamily.Canonical(name)
		if family != osfamily.Embedded && family != osfamily.Other && !compatibleKernel(family, f) {
			return ""
		}
		family = f
	}
	if slices.Contains([]string{osfamily.Linux, osfamily.Windows, osfamily.BSD}, family) {
		return family
	}
	return ""
}

func (g *ObservedItem) namedFamily() (string, bool) {
	base := strings.ToLower(releaseSuffix.ReplaceAllString(strings.TrimSpace(g.Name), ""))
	for _, prefix := range []string{"microsoft ", "apple ", "google ", "rocky "} {
		base = strings.TrimPrefix(base, prefix)
	}
	return osfamily.Known(strings.TrimSuffix(base, " server"))
}

// Match the product independently of nmap's class. In particular a Linux
// kernel does not make a mobile release plausible on a printer.
func (g *ObservedItem) compatibleFamily(target Target, family string) (string, bool) {
	system, known := g.namedFamily()
	switch target.ProductID {
	case "ubuntu", "debian", "valve-steamos", "unraid", "vyos", "talos-linux":
		system = osfamily.Linux
	case "android", "android-tv":
		system = osfamily.Android
	case "apple-ios", "apple-ipados", "apple-tvos", "apple-watchos":
		system = osfamily.IOS
	case "apple-macos":
		system = osfamily.MacOS
	case "cisco-ios":
		// Cisco's IOS has no relation to Apple's iOS.
		system = osfamily.Embedded
	case "":
		// A range may identify Android without a catalog release. Check
		// mobile contradictions even if the class names only its kernel.
		if family == osfamily.Linux && strings.Contains(strings.ToLower(g.Name), "android") {
			return osfamily.Android, true
		}
		if !known {
			return family, true
		}
	default:
		return family, applianceFamily(target.ProductID, family)
	}
	return system, family == "" || compatibleKernel(system, family)
}

func compatibleKernel(system, family string) bool {
	return system == family || system == osfamily.Android && family == osfamily.Linux
}

// Nmap can describe a network OS by its product line (Embedded), or
// by the kernel beneath it. A catalog name alone cannot prove a kernel.
func applianceFamily(product, family string) bool {
	switch family {
	case "", osfamily.Embedded, osfamily.Other:
		return true
	case osfamily.BSD:
		return slices.Contains([]string{"opnsense", "pfsense", "juniper-junos", "truenas"}, product)
	case osfamily.Linux:
		return slices.Contains([]string{
			"asuswrt", "avm-fritz-os", "dd-wrt", "freshtomato", "lg-webos", "openwrt", "oracle-vm-server",
			"qnap-qts", "routeros", "samsung-tizen", "synology-dsm", //nolint:misspell // catalog ID
			"truenas", "ubiquiti-airos",
			"ubiquiti-edgeos", "unifi-os", "victron-venus-os", "volumio", "xcp-ng", "xenserver",
		}, product)
	}
	return false
}

// A recognized network OS can use an embedded class. Other appliances
// supply at most their kernel, even if their name resembles a phone OS.
func (g *ObservedItem) deviceMatch(system string, target Target) bool {
	if system == osfamily.Embedded {
		return target.ProductID == ""
	}
	if target.ProductID == "" && (applianceModel.MatchString(g.Name) ||
		strings.Contains(strings.ToLower(g.Name), "device") || strings.Contains(strings.ToLower(g.Name), "appliance")) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(g.DeviceClass)) {
	case "", "general purpose", "phone":
		return false
	case "printer", "camera":
		return true
	}
	vendor := strings.ToLower(strings.TrimSpace(g.Vendor))
	switch system {
	case osfamily.MacOS, osfamily.IOS:
		return vendor != "apple"
	case osfamily.Android:
		return vendor != "google" && vendor != "android"
	case osfamily.Windows:
		return vendor != "microsoft"
	}
	return target.ProductID == ""
}

func (v *view) contradictsMobileOS(system string) bool {
	if system != osfamily.IOS && system != osfamily.Android {
		return false
	}
	if incompatibleMobileType(v.host.DeviceType) {
		return true
	}
	vendor := strings.TrimSpace(v.host.AdapterVendor)
	if v.host.PhysicalCandidate() && KnownVendor(vendor) &&
		(system == osfamily.IOS) != strings.HasPrefix(strings.ToLower(vendor), "apple") {
		return true
	}
	v.resolveHardware()
	if label := v.hardware.Label; label != nil {
		return v.mobileConflict(system, v.hardware.ProductID, *label)
	}
	if v.hardware.State == AnswerSuggested && len(v.hardware.Suggestions) > 0 {
		best := v.hardware.Suggestions[0]
		return v.mobileConflict(system, best.ProductID, best.Label)
	}
	return false
}

func (v *view) mobileConflict(system string, id *string, label string) bool {
	is := func(family string) bool {
		return id != nil && (*id == family ||
			v.inFamily(productcatalog.Hardware, Target{ProductID: *id}, Target{ProductID: family}))
	}
	if is("apple-mac") || system == osfamily.Android && (is("apple-iphone") || is("apple-ipad")) {
		return true
	}
	model := devicetype.ModelType(label)
	return incompatibleMobileType(model) || desktopModel.MatchString(label) || applianceModel.MatchString(label) ||
		system == osfamily.Android && (model == devicetype.Phone || model == devicetype.Tablet) &&
			v.appleMobileModel(label)
}

func (v *view) appleMobileModel(label string) bool {
	label = strings.ToLower(strings.TrimPrefix(label, "Apple "))
	for _, family := range []string{"apple-iphone", "apple-ipad"} {
		if p, ok := v.Products(family); ok && p.Name != "" && strings.HasPrefix(label, strings.ToLower(p.Name)) {
			return true
		}
	}
	return false
}

func incompatibleMobileType(kind devicetype.Type) bool {
	switch kind {
	case "", devicetype.Phone, devicetype.Tablet, devicetype.TVMedia, devicetype.Unknown:
		return false
	}
	return true
}

// ScanAccuracy describes an accepted fingerprint, never another source
// or a kernel family extracted from a device name.
func (a *OSAnswer) ScanAccuracy() *int {
	if a.NmapGuess == nil || a.Label == nil || a.Evidence == nil || a.Evidence.Source != NmapSource ||
		a.Source == nil || *a.Source != SourceObserved || a.NmapGuess.Accuracy == 0 {
		return nil
	}
	return &a.NmapGuess.Accuracy
}
