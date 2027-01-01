package identity

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Resolver works out what a host is from the operator's decisions and the
// evidence. It is the only place that does. It reads nothing and keeps nothing,
// so equal inputs give equal answers, in whatever order they come.
type Resolver struct {
	Products ProductLookup
	// Assess evaluates the support of an accepted catalog product. Nothing else is
	// ever passed to it: no suggestion, label, local product or disputed answer.
	Assess func(lifecycle.Input) lifecycle.Result
	// Window is how long evidence is fresh, or 0 for the default of 30 days.
	Window time.Duration
}

// ProductLookup finds a product in the catalog in use.
type ProductLookup func(id string) (ProductInfo, bool)

// A local rule can reuse an ID for a product of a different kind. A saved
// decision still names the original product, which is then missing.
func (find ProductLookup) product(kind productcatalog.Kind, t Target) ProductInfo {
	if t.ProductID == "" {
		return ProductInfo{}
	}
	p, ok := find(t.ProductID)
	if !ok || p.Kind != kind {
		return ProductInfo{}
	}
	return p
}

// Label shows a product's name, or its saved ID if the catalog no longer has it.
func (find ProductLookup) Label(kind productcatalog.Kind, t Target) string {
	p := find.product(kind, t)
	return cmp.Or(p.Name, t.Label, t.ProductID)
}

// ProductInfo is what the resolver needs to know about a product.
type ProductInfo struct {
	OSProduct       string
	Model           bool
	OSApplicability string
	OSPlatform      string
	FirmwareVersion bool // reported firmware is the version of this OS
	Kind            productcatalog.Kind
	Name            string
	Parent          string // the family it belongs to
	// Private products exist in this installation only.
	Private bool
	// Overridden means that a local product takes the place of the hints for this
	// one. Observations and decisions still name it.
	Overridden bool
}

// ProductInfo looks up a bundled product. It is a ProductLookup.
func (c *Catalog) ProductInfo(id string) (ProductInfo, bool) {
	p, ok := c.byID[id]
	if !ok {
		return ProductInfo{}, false
	}
	return ProductInfo{Model: p.Model != "", Kind: p.Kind, Name: p.Name, Parent: p.Relations.Parent,
		OSApplicability: p.OSApplicability, OSPlatform: p.OSPlatform, OSProduct: p.OSProduct,
		FirmwareVersion: p.FirmwareVersion}, true
}

// ResolverInput is everything known about one host.
type ResolverInput struct {
	ProductRole         func(string) devicetype.Type // configured role for a hardware product
	RoleSignals         *devicetype.Signals          // when refreshing the final role
	Form                *devicetype.HardwareSignals  // original clues, without a detected OS
	FormOverride        string
	Host                HostFacts
	HardwareMaker       string // only for a physical candidate
	HardwareDescription string // type, only for a host with no better answer
	// Decisions has all decisions of the host or just the live ones.
	Decisions []OperatorDecision
	Reports   []Report
	Ports     []PortState
}

// HostFacts describes the host now.
type HostFacts struct {
	Address        string // empty if it has none
	Period         int64  // in which the host has the address
	ClusterAddress bool   // Kubernetes addresses have services but no device of their own
	Floating       bool   // several hosts can have the address
	Virtual        bool   // it is a virtual machine
	AdapterVendor  string
	DeviceType     devicetype.Type // only a confident or operator-set type
	RoleConfidence int             // classifier score before any OS fingerprint
	LegacyType     bool            // a stored classification with no signals to re-evaluate
	OpenPorts      []devicetype.Port
	HasClosedTCP   bool
	SharedMAC      bool // another active address has the same adapter
}

// PhysicalCandidate reports whether evidence can identify a physical device at this address.
func (h HostFacts) PhysicalCandidate() bool {
	return h.Address != "" && !h.Virtual && !h.Floating && !h.SharedMAC
}

// Strength is how much a report proves.
type Strength string

const (
	StrengthAdapterName Strength = "adapter-name" // a code in the name with corroborating adapter evidence
	strengthPortName    Strength = "port-name"    // name with independent open-port evidence
	StrengthDevice      Strength = "device"       // reviewed model or independently corroborated name
	StrengthReported    Strength = "reported"     // a device's own unrecognized model
	StrengthObserved    Strength = "observed"     // a structured report
	StrengthHint        Strength = "hint"         // a reviewed rule
	StrengthPrivate     Strength = "private"      // a rule of this installation
)

// AdapterSource identifies hints that require the host's own network adapter.
const AdapterSource = "mac-vendor"

func (s Strength) known() bool {
	return s == StrengthObserved || s == StrengthHint || s == StrengthPrivate ||
		s == StrengthDevice || s == StrengthReported || s == strengthPortName || s == StrengthAdapterName
}

// Report is what one source found at one time. Leave out a report whose period
// is not known, and one that a pending MAC conflict puts in doubt.
type Report struct {
	Guess *ObservedItem // the raw nmap fingerprint, never modified
	ID    string        // decides which of two reports of one source at the same time is newer
	Kind  productcatalog.Kind
	// Endpoint is where it was collected. A report about hardware or the OS can come
	// from a port too.
	Endpoint
	Period  int64  // of the address
	Target  Target // empty for an observation of just an OS family
	Release Release
	// ReportedModel is the original model behind a reviewed product, for comparing claims only.
	ReportedModel        string
	ReportedManufacturer string
	// ReportedFirmware belongs to the hardware model in this receiver reply.
	ReportedFirmware string
	// IssuerBrand names only the brand associated with a certificate issuer.
	// It can fill an empty display, never corroborate a decision.
	IssuerBrand string
	// ReportedFamily is the catalog family matched by this same structured reply.
	ReportedFamily string
	// ReportedCodeFamily allows the summary to show the table fallback for an unmapped code.
	ReportedCodeFamily bool
	// AdvertisedCodeProduct maps an endpoint-only label for comparisons and version decoding.
	AdvertisedCodeProduct string
	// ModelCodeMapped marks an explicit mapping, including a family shared
	// by several models.
	ModelCodeMapped bool
	// ModelCodeFallback marks a bundled table that did not recognize the code.
	ModelCodeFallback bool
	// LocalModelTable marks a private suggestion that maps a code to a product.
	LocalModelTable bool
	// Apple is version evidence from the same advertisement as this model.
	Apple *AppleAdvertisement
	// ListenerOS describes the system behind one listener. It can supply an
	// OS answer for a general computer when no host evidence supplies one.
	ListenerOS bool
	// PackageSource is where the software was packaged, "" for its own vendor.
	PackageSource   string
	Source          string
	portName        *nameHint  // the name rule whose listener still needs checking
	AdapterSeen     time.Time  // observation that corroborated this report
	AdapterRequired bool       // discard this report when the adapter observation is no longer eligible
	Appliance       *Appliance // corroborated maker without a catalog product
	// Service separates independent observations of one source, such as
	// multiple advertised services or products in the current PTR set.
	Service    string
	Strength   Strength
	ObservedAt time.Time
}

// PortState is when a port was last found open and closed. The zero time means
// never. Reports from a port count as finding it open without being listed here,
// except advertisements and reports about a virtual host.
type PortState struct {
	Endpoint
	Period             int64 // of the address
	OpenedAt, ClosedAt time.Time
}

// Resolution is the outcome for one host.
type Resolution struct {
	// The role used before any OS fingerprint could influence classification.
	independentType       devicetype.Type
	independentConfidence int
	hardwareAt, osAt      time.Time
	Products              []string
	Identity              HostIdentity
	Established           Established
	// States has the state of each decision except revocations. A decision is live
	// if none of the decisions in the input ends it.
	States map[string]DecisionState
}

// Resolve gives the identity of a host at a time. Later reports don't count.
func (r *Resolver) Resolve(in *ResolverInput, at time.Time) Resolution {
	v := r.newView(in, at, true)
	subjects := v.softwareSubjects()
	software := make([]SoftwareAnswer, 0, len(subjects))
	for _, s := range subjects {
		a := v.answer(s)
		v.assess(a)
		software = append(software, a.software())
	}
	return v.result(software)
}

// DetectedOS is the answer about the OS without the operator's pins, but without
// rejected ones too. The OS can be confirmed only if the answer is accepted and
// the requested family or firmware matches.
func (r *Resolver) DetectedOS(in *ResolverInput, at time.Time) OSAnswer {
	return r.newView(in, at, false).result(nil).Identity.OS
}

// subject is a question that has one answer. target is set for software only,
// where each product has its own.
type subject struct {
	kind   productcatalog.Kind
	scope  Scope
	target Target
}

// knowledge is all that counts for a subject.
type knowledge struct {
	answers    []*OperatorDecision // select and unknown, oldest first
	rejections []*OperatorDecision // oldest first
	reports    []*Report           // the most telling first, see compareReports
	brands     []*Report           // last-resort issuer hints, kept out of the evidence for a choice
}

// view is the input of one host, reduced to what counts at a time.
type view struct {
	maker string
	role  *devicetype.Result
	*Resolver
	at            time.Time
	host          HostFacts
	ports         map[Endpoint]PortState
	subjects      map[subject]*knowledge
	states        map[string]DecisionState
	form          devicetype.HardwareResult
	hardware      *answered
	os            *answered
	fingerprint   *Report
	listenerOS    []*Report
	fullOS        bool
	applicability string
}

func (v *view) result(software []SoftwareAnswer) Resolution {
	os := v.system()
	facts := Established{Role: v.role, OS: os.establishedOS(),
		ModelAnswered:    v.Products.modelAnswered(&v.hardware.Answer),
		ModelUserDecided: v.hardware.userDecided(), HardwareManufacturer: v.maker != ""}
	facts.SoftwareDecisions = v.softwareDecisions()
	v.hardware.showHardware(v.Products, v.maker)
	host := HostIdentity{Form: v.form, Hardware: v.hardware.Answer, OS: os, Software: software}
	host.OS.show(os.Family, os.Version, "")
	for i := range software {
		software[i].show(nil, nil, "")
	}
	slices.SortStableFunc(software, func(a, b SoftwareAnswer) int {
		return cmp.Compare(b.priority(), a.priority())
	})
	role := v.host.DeviceType
	if v.host.LegacyType {
		role = devicetype.Unknown
	}
	return Resolution{independentType: role, independentConfidence: v.host.RoleConfidence,
		Identity: host, Products: host.membership(v.Products), States: v.states, Established: facts,
		hardwareAt: v.choiceTime(host.Hardware.DecisionIDs), osAt: v.choiceTime(host.OS.DecisionIDs)}
}

func (v *view) softwareDecisions() []OperatorDecision {
	var decisions []OperatorDecision
	for s, known := range v.subjects {
		if s.kind != productcatalog.Software {
			continue
		}
		for _, d := range known.answers {
			decisions = append(decisions, *d)
		}
		for _, d := range known.rejections {
			decisions = append(decisions, *d)
		}
	}
	slices.SortFunc(decisions, func(a, b OperatorDecision) int { return strings.Compare(a.ID, b.ID) })
	return decisions
}

func (r *Resolver) newView(in *ResolverInput, at time.Time, includePins bool) *view {
	v := r.evidence(in, at, includePins)
	direct := v.independentOS()
	v.form = resolveForm(in, direct, includePins)
	v.host.Virtual = v.form.Hardware == devicetype.Virtual
	v.resolveHardware(in)
	v.finalize(direct, in.RoleSignals, in.ProductRole)
	return v
}

// A. Ownership, independent role and form clues, and live decisions.
// A confirmation read removes the pins before any derived answer uses them.
func (r *Resolver) evidence(in *ResolverInput, at time.Time, includePins bool) *view {
	v := &view{Resolver: r, at: at, host: in.Host, ports: make(map[Endpoint]PortState),
		subjects: make(map[subject]*knowledge), states: make(map[string]DecisionState, len(in.Decisions))}
	v.host.Address = canonicalAddress(in.Host.Address)
	for _, p := range in.Ports {
		if p.Endpoint = p.canonical(); v.current(p.Endpoint, p.Period) {
			v.addPort(p)
		}
	}
	v.addReports(in.Reports)
	v.addDecisions(in.Decisions)
	if !includePins {
		v.known(osSubject).answers = nil
	}
	return v
}

var osSubject = subject{kind: productcatalog.OS, scope: HostScope()}

// B. A fingerprint always waits for applicability and model checks. Do
// not let it suppress a direct reply that could establish the guest form.
func (v *view) independentOS() *answered {
	k := v.known(osSubject)
	raw := k.reports
	if v.fingerprint != nil {
		k.reports = slices.DeleteFunc(slices.Clone(raw), func(r *Report) bool { return r.Guess != nil })
	}
	a := v.answer(osSubject)
	k.reports = raw
	return a
}

// C. Only a direct answer or the operator can corroborate a shared NIC.
func resolveForm(in *ResolverInput, direct *answered, includePins bool) devicetype.HardwareResult {
	switch {
	case in.Host.ClusterAddress:
		return devicetype.HardwareResult{Hardware: devicetype.HardwareUnknown}
	case in.FormOverride != "":
		return devicetype.HardwareResult{Hardware: in.FormOverride}
	case in.Host.Virtual:
		return devicetype.HardwareResult{Hardware: devicetype.Virtual}
	case in.Form == nil:
		return devicetype.HardwareResult{Hardware: devicetype.HardwareUnknown}
	}
	signals := *in.Form
	if !includePins || !signals.OSManual || direct.State != AnswerUnidentified {
		signals.OSFamily = ""
	}
	if direct.State == AnswerAccepted {
		signals.OSFamily = direct.release.Family
		signals.OSManual = *direct.Source == SourceOperator
	}
	return devicetype.ClassifyHardware(signals)
}

// D. Weigh the device once, with the form fixed. Descriptions never
// participate in the decision about applicability.
func (v *view) resolveHardware(in *ResolverInput) {
	s := subject{kind: productcatalog.Hardware, scope: HostScope()}
	k := v.known(s)
	k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool {
		if r.IssuerBrand != "" {
			r.Target = Target{ProductID: r.IssuerBrand}
			if v.weigh(r) {
				k.brands = append(k.brands, r)
			}
			return true
		}
		if r.Strength == strengthPortName {
			p := v.Products.product(r.Kind, r.Target)
			return !v.host.PhysicalCandidate() || p.Name == "" || p.Private || p.Overridden
		}
		return !v.weigh(r)
	})
	if !v.receiverCanDescribeHardware(k) {
		k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool {
			return capability.ReportsDeviceInformation(r.Source)
		})
	}
	v.hardware = v.answer(s)
	v.applicability = v.osApplicability()
	if !v.host.ClusterAddress && v.host.PhysicalCandidate() {
		v.maker = cmp.Or(v.hardware.reportedManufacturer, strings.TrimSpace(in.HardwareMaker))
	}
	if !v.host.ClusterAddress && v.hardware.State == AnswerUnidentified && len(v.hardware.Suggestions) == 0 {
		description := in.HardwareDescription
		if v.maker != "" {
			description = strings.TrimSuffix(in.HardwareMaker+" · "+description, " · ")
		}
		v.hardware.Description = nullable(description)
	}
}

// A receiver endpoint cannot describe the hardware of a guest or a
// general-purpose computer known by its role or its own hardware evidence.
func (v *view) receiverCanDescribeHardware(k *knowledge) bool {
	if !v.host.PhysicalCandidate() || v.host.DeviceType == devicetype.VirtualMachine ||
		roleOSApplicability(v.host.DeviceType) == OSGeneral {
		return false
	}
	return !slices.ContainsFunc(k.reports, func(r *Report) bool {
		return !capability.ReportsDeviceInformation(r.Source) &&
			(r.Strength == StrengthObserved || r.Strength == strengthPortName) &&
			r.Target.ProductID != "" && v.eligible(k, r) && v.hardwareOSApplicability(r.Target.ProductID) == OSGeneral
	})
}

// E. Only now may a fingerprint compete with a direct answer. Discarded
// answers are never assessed, including a direct reply replaced by a scan.
func (v *view) finalize(direct *answered, role *devicetype.Signals, productRole func(string) devicetype.Type) {
	k := v.known(osSubject)
	apple := v.addAppleSystems(k)
	switch {
	case v.applicability == OSEmbedded:
		k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool {
			return r.Guess != nil || r.Target == (Target{})
		})
		v.os = v.answer(osSubject)
	case v.fingerprint != nil:
		v.filterOSGuesses()
		v.os = v.answer(osSubject)
	case apple:
		v.os = v.answer(osSubject)
	default:
		v.os = direct
	}
	v.resolveReceiverFirmware()
	v.resolveListenerOS(k)
	if role != nil {
		signals := *role
		signals.Form = &v.form
		v.system().establishedOS().ApplyRoleEvidence(&signals)
		v.role = v.finalRole(signals, productRole)
	}
	v.assess(v.hardware)
	v.assess(v.os)
}

func (v *view) finalRole(signals devicetype.Signals, productRole func(string) devicetype.Type) *devicetype.Result {
	source, detail := v.hardware.configuredRoleEvidence()
	if source != "" && productRole != nil {
		if typ := productRole(*v.hardware.ProductID); typ != "" {
			const points = 90
			return &devicetype.Result{
				Type: typ, Confidence: points, Scores: map[devicetype.Type]int{typ: points},
				Evidence: []devicetype.Evidence{{Source: source, Detail: detail, Points: points}},
			}
		}
	}
	result := devicetype.Classify(signals)
	return &result
}

func (a *answered) configuredRoleEvidence() (source devicetype.EvidenceSource, detail string) {
	switch {
	case a.ProductID == nil:
		return "", ""
	case a.portName != nil:
		return devicetype.EvidenceNamePort, "Network name and open " + a.portName.RequiredOpenPort
	case a.Source != nil && *a.Source == SourceOperator:
		return devicetype.EvidenceHardwareManual, *a.ProductID
	default:
		return "", ""
	}
}

func (v *view) known(s subject) *knowledge {
	k := v.subjects[s]
	if k == nil {
		k = &knowledge{}
		v.subjects[s] = k
	}
	return k
}

// current reports whether something was found at the address of the host since it
// has it. What another owner left behind never counts.
func (v *view) current(e Endpoint, period int64) bool {
	return v.host.Address != "" && e.Address == v.host.Address && period == v.host.Period
}

func (v *view) fresh(observed time.Time) bool {
	return v.at.Sub(observed) < Policy{ObservationMaxAge: v.Window}.ObservationWindow()
}

func (v *view) addPort(p PortState) {
	known := v.ports[p.listener()]
	if p.OpenedAt.After(known.OpenedAt) && !p.OpenedAt.After(v.at) {
		known.OpenedAt = p.OpenedAt
	}
	if p.ClosedAt.After(known.ClosedAt) && !p.ClosedAt.After(v.at) {
		known.ClosedAt = p.ClosedAt
	}
	v.ports[p.listener()] = known
}

// closedSince reports whether a port was found closed at or after a time.
func (v *view) closedSince(e Endpoint, at time.Time) bool {
	closed := v.ports[e.listener()].ClosedAt
	return e.Port != 0 && !closed.IsZero() && !closed.Before(at)
}

// A name is host scoped. Only a current listener observation at that address
// can corroborate it; a report about a service cannot supply the open port.
func (v *view) portCorroborates(r *Report) bool {
	port := r.portName.port
	endpoint := Endpoint{Address: r.Address, Transport: port.Protocol, Port: port.Number}
	opened := v.ports[endpoint].OpenedAt
	return !opened.IsZero() && v.fresh(opened) && !v.closedSince(endpoint, opened)
}

// An advertisement names the listener whose closure invalidates it, but
// cannot reopen that listener or reactivate a software decision.
func (r *Report) opensPort() bool {
	return r.Port != 0 && !r.ListenerOS && r.VirtualHost == "" &&
		r.Source != mdnsServiceSource && r.Source != mdnsDeviceSource
}

// Check explicit listeners before decoding any report as an open port.
func (v *view) currentReports(reports []Report) []*Report {
	current := make([]*Report, 0, len(reports))
	for i := range reports {
		report := reports[i]
		// A reviewed rule reading nmap's text is neither an independent
		// source nor a replacement for the underlying fingerprint.
		if report.Source == NmapSource && report.Strength == StrengthHint {
			continue
		}
		report.Endpoint = report.canonical()
		if !report.Strength.known() || !v.current(report.Endpoint, report.Period) || report.ObservedAt.After(v.at) {
			continue
		}
		if report.portName == nil || v.portCorroborates(&report) {
			current = append(current, &report)
		}
	}
	return current
}

// addReports keeps the newest report of each source on each endpoint and advertised
// service, for software of each product there, unless its port closed since.
func (v *view) addReports(reports []Report) {
	current := v.currentReports(reports)
	for _, report := range current {
		if report.opensPort() {
			v.addPort(PortState{Endpoint: report.Endpoint, OpenedAt: report.ObservedAt})
		}
	}
	type reporter struct {
		source, service string
		// A plain name hint cannot replace a report with an independent listener.
		portName bool
		subject
		Endpoint
	}
	by := func(r *Report) reporter {
		return reporter{r.Source, r.Service, r.portName != nil, subjectOf(r), r.Endpoint}
	}
	newest := make(map[reporter]*Report)
	current = slices.DeleteFunc(current, func(r *Report) bool {
		if v.closedSince(r.Endpoint, r.ObservedAt) {
			return true
		}
		if n := newest[by(r)]; n == nil || r.compareAge(n) > 0 {
			newest[by(r)] = r
		}
		return false
	})
	slices.SortFunc(current, compareReports)
	for _, r := range current {
		// One report can name several products. The newest one replaces what the source
		// said before, also if it says nothing itself.
		if r.compareAge(newest[by(r)]) == 0 && v.includeReport(r) {
			k := v.known(subjectOf(r))
			if r.Kind == productcatalog.OS && r.ListenerOS {
				v.listenerOS = append(v.listenerOS, r)
			} else {
				k.reports = append(k.reports, r)
			}
		}
	}
}

// Hardware reports need the result of the guest check before weighing.
func (v *view) includeReport(r *Report) bool {
	return r.Kind == productcatalog.Hardware || v.weigh(r)
}

// weigh settles the strength of a report. It is false if the report says nothing.
func (v *view) weigh(r *Report) bool {
	if !v.hasRequiredAdapter(r) {
		return false
	}
	if r.Strength == StrengthAdapterName {
		return v.reviewedDeviceProduct(r)
	}
	if r.Strength == StrengthDevice || r.Strength == StrengthReported {
		return v.weighDevice(r)
	}
	if r.Guess != nil {
		v.fingerprint = r
	}
	if r.Source == AdapterSource && (r.Target.ProductID == "" || !v.host.PhysicalCandidate()) {
		return false
	}
	if r.Kind == productcatalog.Software && r.Port == 0 {
		return false
	}
	if r.Target.key() == (Target{}) {
		return r.Kind == productcatalog.OS && r.Strength == StrengthObserved && r.Release.Family != ""
	}
	return r.Strength != StrengthHint || !v.Products.product(r.Kind, r.Target).Overridden
}

// Reviewed device evidence still respects local replacements. A name loses
// its corroboration when the independent observation of the adapter expires.
func (v *view) weighDevice(r *Report) bool {
	if r.Strength == StrengthReported {
		return r.Kind == productcatalog.Hardware && r.Target.ProductID == "" && r.Target.Label != ""
	}
	if r.Kind != productcatalog.Hardware {
		return false
	}
	if r.Appliance != nil {
		return v.weighAppliance(r)
	}
	if !v.reviewedDeviceProduct(r) {
		return false
	}
	r.Strength = StrengthObserved
	if !v.host.PhysicalCandidate() || !r.AdapterSeen.IsZero() && !v.currentAdapter(r.AdapterSeen) {
		r.Strength, r.AdapterSeen = StrengthHint, time.Time{}
	}
	return true
}

func (v *view) reviewedDeviceProduct(r *Report) bool {
	p := v.Products.product(r.Kind, r.Target)
	return r.Kind == productcatalog.Hardware && p.Name != "" && !p.Private && !p.Overridden
}

func (v *view) hasRequiredAdapter(r *Report) bool {
	return !r.AdapterRequired && r.Strength != StrengthAdapterName ||
		v.host.PhysicalCandidate() && !r.AdapterSeen.IsZero() && v.currentAdapter(r.AdapterSeen)
}

func (v *view) currentAdapter(seen time.Time) bool {
	return !seen.After(v.at) && v.fresh(seen)
}

func (v *view) weighAppliance(r *Report) bool {
	if r.Target != (Target{Label: r.Appliance.Label()}) {
		return false
	}
	if v.host.PhysicalCandidate() && v.currentAdapter(r.AdapterSeen) {
		r.Strength = StrengthObserved
	} else {
		r.Target.Label, r.Appliance = r.Appliance.Maker, nil
		r.Strength, r.AdapterSeen = StrengthHint, time.Time{}
	}
	return true
}

func subjectOf(r *Report) subject {
	if r.Kind == productcatalog.Software {
		return subject{r.Kind, EndpointScope(r.Endpoint), r.Target.key()}
	}
	return subject{kind: r.Kind, scope: HostScope()}
}

// compareAge orders the reports of one source.
func (r *Report) compareAge(other *Report) int {
	return cmp.Or(r.ObservedAt.Compare(other.ObservedAt), strings.Compare(r.ID, other.ID))
}

// compareReports puts the newest report first. IDs mean nothing between sources,
// so the name of the source orders reports of the same time.
func compareReports(a, b *Report) int {
	return cmp.Or(b.ObservedAt.Compare(a.ObservedAt), strings.Compare(a.shownSource(), b.shownSource()),
		strings.Compare(a.Target.ProductID, b.Target.ProductID), strings.Compare(a.Target.Label, b.Target.Label),
		strings.Compare(a.Release.Family, b.Release.Family), a.AdapterSeen.Compare(b.AdapterSeen),
		strings.Compare(b.requiredOpenPort(), a.requiredOpenPort()))
}

func (r *Report) requiredOpenPort() string {
	if r.portName != nil {
		return r.portName.RequiredOpenPort
	}
	return ""
}

// shownSource never names a private rule.
func (r *Report) shownSource() string {
	if r.Strength == StrengthPrivate {
		return string(StrengthPrivate)
	}
	return r.Source
}

func (v *view) addDecisions(decisions []OperatorDecision) {
	ended := make(map[string]DecisionState)
	for i := range decisions {
		for _, id := range decisions[i].Supersedes {
			ended[id] = DecisionSuperseded
			if decisions[i].Action == ActionRevoke {
				ended[id] = DecisionRevoked
			}
		}
	}
	live := make([]*OperatorDecision, 0, len(decisions))
	for i := range decisions {
		d := decisions[i]
		if d.Action == ActionRevoke {
			continue
		}
		d.Scope.Endpoint = d.Scope.canonical()
		v.states[d.ID] = cmp.Or(ended[d.ID], DecisionLive)
		switch {
		case ended[d.ID] != "":
		case v.applies(&d):
			live = append(live, &d)
		default:
			v.states[d.ID] = DecisionInactive
		}
	}
	slices.SortFunc(live, func(a, b *OperatorDecision) int {
		return cmp.Or(a.DecidedAt.Compare(b.DecidedAt), strings.Compare(a.ID, b.ID))
	})
	for _, d := range live {
		s := subject{kind: d.Kind, scope: d.Scope}
		if d.Kind == productcatalog.Software {
			s.target = d.Target.key()
		}
		k := v.known(s)
		if d.Action == ActionReject {
			k.rejections = append(k.rejections, d)
		} else {
			k.answers = append(k.answers, d)
		}
	}
}

// applies reports whether a live decision counts now. A port that nobody looked at
// since the host has the address is taken to be open.
func (v *view) applies(d *OperatorDecision) bool {
	return d.Kind != productcatalog.Software || d.Scope.Address == v.host.Address &&
		!v.closedSince(d.Scope.Endpoint, v.ports[d.Scope.listener()].OpenedAt)
}

// softwareSubjects lists the software that a decision or fresh evidence names, in
// the order of responses. Expired reports only support a choice.
func (v *view) softwareSubjects() []subject {
	var out []subject
	for s, known := range v.subjects {
		if s.kind == productcatalog.Software && (len(known.answers)+len(known.rejections) > 0 ||
			slices.ContainsFunc(known.reports, func(r *Report) bool { return v.fresh(r.ObservedAt) })) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b subject) int {
		return cmp.Or(strings.Compare(a.scope.Address, b.scope.Address),
			strings.Compare(a.scope.Transport, b.scope.Transport), cmp.Compare(a.scope.Port, b.scope.Port),
			strings.Compare(a.scope.VirtualHost, b.scope.VirtualHost),
			strings.Compare(strings.ToLower(v.Products.Label(a.kind, a.target)),
				strings.ToLower(v.Products.Label(b.kind, b.target))),
			strings.Compare(a.target.ProductID, b.target.ProductID))
	})
	return out
}

// inFamily reports whether family contains the product, at any level.
func (v *view) inFamily(kind productcatalog.Kind, t, family Target) bool {
	for p := v.Products.product(kind, t); p.Parent != "" && family.ProductID != ""; {
		if p.Parent == family.ProductID {
			return true
		}
		p = v.Products.product(kind, Target{ProductID: p.Parent})
	}
	return false
}
