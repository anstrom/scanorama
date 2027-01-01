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

// ImportSource marks a report from an imported list, not from the host.
const ImportSource = "inventory-import"

const (
	OSGeneral      = "general"
	OSEmbedded     = "embedded"
	OSUndetermined = "undetermined"
)

// Only an identified model or an independent device type can establish
// applicability. A guest never inherits its physical host's platform.
func (v *view) osApplicability() string {
	if v.host.ClusterAddress || v.host.DeviceType == devicetype.ClusterAddress ||
		v.host.DeviceType == devicetype.ServiceAddress {
		return ""
	}
	if v.host.Virtual || v.host.DeviceType == devicetype.VirtualMachine {
		return OSGeneral
	}
	if v.hardware.ProductID != nil {
		if applicability := v.hardwareOSApplicability(*v.hardware.ProductID); applicability != "" {
			return applicability
		}
	}
	return roleOSApplicability(v.host.DeviceType)
}

func (v *view) hardwareOSApplicability(id string) string {
	p := v.Products.product(productcatalog.Hardware, Target{ProductID: id})
	for p.Kind == productcatalog.Hardware {
		if p.OSApplicability != "" {
			return p.OSApplicability
		}
		p = v.Products.product(productcatalog.Hardware, Target{ProductID: p.Parent})
	}
	return ""
}

func roleOSApplicability(role devicetype.Type) string {
	switch role {
	case devicetype.Server, devicetype.Workstation, devicetype.Laptop, devicetype.Phone, devicetype.Tablet,
		devicetype.Hypervisor:
		return OSGeneral
	case devicetype.Router, devicetype.Switch, devicetype.AccessPoint, devicetype.Firewall, devicetype.NAS,
		devicetype.Printer, devicetype.Camera, devicetype.TVMedia, devicetype.Appliance, devicetype.Climate,
		devicetype.Energy, devicetype.IoT, devicetype.SmartHome, devicetype.GameConsole, devicetype.VoIP,
		devicetype.Wearable:
		return OSEmbedded
	}
	return OSUndetermined
}

// A receiver's reported release applies to the host only after the same
// catalog hardware model is accepted and the catalog identifies it as embedded.
// A catalog that knows the system of the hardware names it. Then the release
// only adds the version, and only if the two are numbered alike.
func (v *view) resolveReceiverFirmware() {
	h := v.hardware
	if v.os.State != AnswerUnidentified || h.State != AnswerAccepted || h.ProductID == nil ||
		v.applicability != OSEmbedded || v.hardwareOSApplicability(*h.ProductID) != OSEmbedded {
		v.catalogOS()
		return
	}
	models := v.known(subject{kind: productcatalog.Hardware, scope: HostScope()})
	os := v.known(osSubject)
	var found []*Report
	for _, report := range models.reports {
		if report.Target.ProductID != *h.ProductID || report.ReportedFirmware == "" ||
			report.Strength != StrengthObserved || !v.eligible(models, report) {
			continue
		}
		firmware := &Report{
			Kind: productcatalog.OS, Target: Target{Label: "Firmware"},
			Release:  Release{Version: report.ReportedFirmware},
			Strength: StrengthObserved, Source: report.Source, ObservedAt: report.ObservedAt,
			Endpoint: report.Endpoint, Period: report.Period,
		}
		if v.eligible(os, firmware) {
			found = append(found, firmware)
		}
	}
	v.catalogOS()
	if len(found) == 0 {
		return
	}
	if v.os.State != AnswerUnidentified {
		if v.Products.product(productcatalog.OS, v.hardwareSystem(*h.ProductID)).FirmwareVersion {
			slices.SortFunc(found, func(a, b *Report) int { return b.ObservedAt.Compare(a.ObservedAt) })
			v.os.release.Version = newestRelease(found).Version
		}
		return
	}
	os.reports = append(os.reports, found...)
	v.os = v.resolveAnswer(osSubject)
}

// Phase E only. This is a property of the accepted hardware, never an
// observation that can corroborate a choice, renew support or establish form.
func (v *view) catalogOS() {
	h, a := v.hardware, v.os
	if a.State != AnswerUnidentified || h.ProductID == nil || h.Evidence == nil ||
		!v.host.PhysicalCandidate() || v.applicability == "" || v.host.DeviceType == devicetype.VirtualMachine {
		return
	}
	// Unresolved direct reports still outrank the hardware specification.
	k := v.known(osSubject)
	for _, r := range k.reports {
		if r.Strength == StrengthObserved && v.eligible(k, r) {
			return
		}
	}
	target := v.hardwareSystem(*h.ProductID)
	os := v.Products.product(productcatalog.OS, target)
	if os.Name == "" || os.Private || os.Overridden || slices.ContainsFunc(k.rejections,
		func(d *OperatorDecision) bool { return d.Target.key() == target }) {
		return
	}
	a.State, a.Source = AnswerAccepted, nullable(SourceCatalog)
	a.ProductID, a.Label = nullable(target.ProductID), nullable(os.Name)
	a.Evidence = &AnswerEvidence{
		Source: string(SourceCatalog), State: h.Evidence.State, ObservedAt: h.Evidence.ObservedAt,
	}
	if os.OSPlatform != productcatalog.Firmware {
		a.release.Family = os.OSPlatform
	}
	a.Suggestions, a.SuggestionState = []Suggestion{}, SuggestionsEmpty
}

func (v *view) hardwareSystem(id string) Target {
	for id != "" {
		p := v.Products.product(productcatalog.Hardware, Target{ProductID: id})
		if p.Private || p.Overridden {
			break
		}
		if p.OSProduct != "" {
			return Target{ProductID: p.OSProduct}
		}
		id = p.Parent
	}
	return Target{}
}

// Use endpoint OS evidence only after the host and its hardware have had
// their say. It can't infer the host's form or renew host support.
func (v *view) resolveListenerOS(k *knowledge) {
	if len(v.listenerOS) == 0 || (v.applicability != OSGeneral && v.applicability != OSUndetermined) ||
		v.os.SuggestionState == SuggestionsConflicting {
		return
	}
	refine := v.hasLinuxKernelAnswer()
	if v.os.State != AnswerUnidentified && !refine {
		return
	}
	hostReports := k.reports
	k.reports = v.completeListenerOS()
	listener := v.resolveAnswer(osSubject)
	k.reports = hostReports
	switch {
	case refine:
		if listener.State != AnswerAccepted || listener.ProductID == nil {
			return
		}
		distribution := Report{Kind: productcatalog.OS, Target: Target{ProductID: *listener.ProductID},
			Release: listener.release}
		if !v.moreSpecific(&distribution, v.fingerprint) {
			return
		}
	case listener.State == AnswerUnidentified && listener.SuggestionState == SuggestionsEmpty:
		return
	}
	listener.supportInput, listener.listenerOS = nil, true
	v.os = listener
}

// completeListenerOS leaves out a statement without a release if another
// current one gives the release of the same system: it says less, also when newer.
func (v *view) completeListenerOS() []*Report {
	released := make(map[Target]bool)
	for _, r := range v.listenerOS {
		if r.Release.Version != "" && v.fresh(r.ObservedAt) {
			released[r.Target] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(v.listenerOS), func(r *Report) bool {
		return r.Release.Version == "" && released[r.Target]
	})
}

// Only a family-only fingerprint can be refined. keepGuess can reduce other
// matches to their family too, so also check the original match names.
func (v *view) hasLinuxKernelAnswer() bool {
	scan := v.fingerprint
	if v.os.State != AnswerAccepted || v.os.Source == nil || *v.os.Source != SourceObserved ||
		v.os.Evidence == nil || v.os.Evidence.Source != NmapSource || scan == nil || scan.Target != (Target{}) ||
		scan.Release.Family != osfamily.Linux {
		return false
	}
	names := scan.Guess.MatchNames
	if len(names) == 0 {
		names = strings.Split(scan.Guess.Name, " or ")
	}
	return slices.ContainsFunc(names, func(name string) bool {
		return linuxKernelName.MatchString(strings.TrimSpace(name))
	})
}

var linuxKernelName = regexp.MustCompile(`(?i)^linux(?: \d[\d.x-]*(?: - \d[\d.x-]*)?)?$`)

func (v *view) system() OSAnswer {
	answer := v.answer(subject{kind: productcatalog.OS, scope: HostScope()}).os()
	if v.applicability == "" {
		return answer
	}
	answer.Applicability = v.applicability
	answer.listenerOS = v.os != nil && v.os.listenerOS
	answer.hostReported = !answer.listenerOS && answer.State == AnswerAccepted && *answer.Source != SourceCatalog &&
		v.hostReports(answer)
	if scan := v.fingerprint; scan != nil && v.fresh(scan.ObservedAt) {
		guess := *scan.Guess
		guess.Family = osfamily.Refine(guess.Family, guess.Name)
		answer.NmapGuess = &guess
		answer.FingerprintAccepted = v.fullOS && answer.State == AnswerAccepted &&
			answer.Evidence != nil && answer.Evidence.Source == NmapSource
	}
	return answer
}

// eligible holds for a recent report that no user rejected.
func (v *view) eligible(k *knowledge, r *Report) bool {
	return v.fresh(r.ObservedAt) && !slices.ContainsFunc(k.rejections, func(d *OperatorDecision) bool {
		return d.Target.key() == r.Target.key()
	})
}

// hostReports looks for the host's own word among all reports that agree with
// the answer. An imported list and a fingerprint are not that.
func (v *view) hostReports(answer OSAnswer) bool {
	own := func(source string) bool { return source != ImportSource && source != NmapSource }
	if answer.Evidence != nil && own(answer.Evidence.Source) {
		return true
	}
	k := v.known(subject{kind: productcatalog.OS, scope: HostScope()})
	return answer.Family != nil && slices.ContainsFunc(k.reports, func(r *Report) bool {
		return r.Guess == nil && r.Strength == StrengthObserved && own(r.Source) && v.eligible(k, r) &&
			osfamily.Canonical(r.Release.Family) == osfamily.Canonical(*answer.Family)
	})
}

// Filter after replacement so that a poor match still retires the previous
// scan. A rule matching the fingerprint itself is not independent evidence.
func (v *view) filterOSGuesses() {
	k := v.known(subject{kind: productcatalog.OS, scope: HostScope()})
	// Only a direct OS observation can displace a fingerprint. A rule
	// matching text from the same source still supplies just a suggestion.
	eligible := func(r *Report) bool { return v.eligible(k, r) }
	i := slices.IndexFunc(k.reports, func(r *Report) bool { return r.Guess != nil })
	if i < 0 {
		return
	}
	scan := k.reports[i]
	// A stale match can date an operator's choice, but cannot displace a current reply.
	if !v.fresh(scan.ObservedAt) {
		if !v.keepGuess(scan) {
			k.reports = slices.Delete(k.reports, i, i+1)
		}
		return
	}
	direct := slices.ContainsFunc(k.reports, func(r *Report) bool {
		return r.Guess == nil && r.Strength == StrengthObserved && r.Source != ImportSource && eligible(r) &&
			(r.Source != smbSource ||
				!scan.Guess.ReplacesSMB(scan.ObservedAt, r.ObservedAt, r.Release.Family, r.Target.Label))
	})
	if direct || !eligible(scan) || !v.keepGuess(scan) {
		k.reports = slices.Delete(k.reports, i, i+1)
		return
	}
	k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool { return r.Source == smbSource && eligible(r) })
}

// ReplacesSMB lets a later exact fingerprint establish an OS change.
// An equally recent reply or a more specific name for the same OS wins.
func (g *ObservedItem) ReplacesSMB(at, smbAt time.Time, family, smbName string) bool {
	guess := osfamily.Refine(g.Family, g.Name)
	if family == osfamily.Embedded && osfamily.IsEmbeddedWindows(smbName) {
		family = osfamily.Windows
	}
	return at.After(smbAt) && g.Accuracy == 100 && g.PortEvidence() == devicetype.OSPortsOpenAndClosed &&
		!g.AmbiguousClasses && guess != "" && guess != osfamily.Embedded &&
		guess != osfamily.Other && guess != family &&
		!stackName.MatchString(g.Name) && !g.conflictingNames(guess)
}

var (
	stackName     = regexp.MustCompile(`(?i)\blwip\b`)
	releaseSuffix = regexp.MustCompile(` \d[0-9.xX-]*$`)
)

// A numeric release may be part of the match name instead of the class.
func (c *Catalog) versionedTarget(name string, target Target, release *Release) Target {
	if target.ProductID != "" || strings.Contains(name, " or ") || strings.Contains(name, " - ") {
		return target
	}
	short, _, _ := strings.Cut(name, " (")
	base := releaseSuffix.ReplaceAllString(short, "")
	version := strings.TrimSpace(strings.TrimPrefix(short, base))
	if version == "" {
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
	if g.Accuracy <= 0 || g.Accuracy > 100 || g.OpenAndClosedTCP == nil && !v.host.HasClosedTCP {
		return false, false
	}
	usable, exact = devicetype.OSMatchQuality(devicetype.Signals{
		OSAccuracy: g.Accuracy, OpenPorts: v.host.OpenPorts, HasClosedPort: v.host.HasClosedTCP,
		OSPortEvidence: g.PortEvidence(),
	})
	return usable, exact && g.OpenAndClosedTCP != nil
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
	if !usable || g.AmbiguousClasses || stackName.MatchString(g.Name) {
		return false
	}
	platform := v.Products.product(productcatalog.OS, r.Target).OSPlatform
	if platform == productcatalog.Firmware {
		return false
	}
	system := family
	if platform != "" {
		if family != "" && !compatibleKernel(platform, family) {
			return false
		}
		system = platform
	}
	if g.conflictingNames(system) || v.contradictsMobileOS(system, g.DeviceClass) {
		return false
	}
	if exact && platform != "" {
		v.fullOS = true
		if family == osfamily.Linux && system == osfamily.Android {
			r.Release.Family = system
		}
		return true
	}
	// The normalized class may stand alone. Never copy a match name,
	// product line or kernel generation into an inventory label.
	switch family {
	case osfamily.Linux, osfamily.Windows, osfamily.MacOS, osfamily.BSD:
		// Classification can still use an exact name, such as Windows Server.
		v.fullOS = exact
		r.Target, r.Release = Target{}, Release{Family: family}
		return true
	}
	return false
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

func compatibleKernel(system, family string) bool {
	return system == family || system == osfamily.Android && family == osfamily.Linux
}

func (v *view) contradictsMobileOS(system, class string) bool {
	if system != osfamily.IOS && system != osfamily.Android {
		return false
	}
	// An exact mobile name on a non-mobile nmap class is contradictory.
	switch strings.ToLower(strings.TrimSpace(class)) {
	case "", "general purpose", "phone", "tablet":
	default:
		return true
	}
	if incompatibleMobileType(v.host.DeviceType) {
		return true
	}
	vendor := strings.TrimSpace(v.host.AdapterVendor)
	if v.host.PhysicalCandidate() && KnownVendor(vendor) &&
		(system == osfamily.IOS) != strings.HasPrefix(strings.ToLower(vendor), "apple") {
		return true
	}
	if label := v.hardware.Label; label != nil {
		return v.mobileConflict(system, v.hardware.ProductID, *label)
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
	return incompatibleMobileType(model) ||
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
