package identity

import (
	"cmp"
	"slices"
	"strings"
	"time"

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
	OSApplicability string
	OSPlatform      string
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
	return ProductInfo{Kind: p.Kind, Name: p.Name, Parent: p.Relations.Parent,
		OSApplicability: p.OSApplicability, OSPlatform: p.OSPlatform}, true
}

// ResolverInput is everything known about one host.
type ResolverInput struct {
	GuestCheck          *devicetype.HardwareSignals // unresolved hardware form without an OS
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
	StrengthDevice   Strength = "device"   // reviewed model or independently corroborated name
	StrengthReported Strength = "reported" // a device's own unrecognized model
	StrengthObserved Strength = "observed" // a structured report
	StrengthHint     Strength = "hint"     // a reviewed rule
	StrengthPrivate  Strength = "private"  // a rule of this installation
	// StrengthVendor is the vendor of the network adapter. It is a hint if a
	// reviewed rule maps it to a product and the adapter is the host's own, and
	// says nothing otherwise.
	StrengthVendor Strength = "vendor"
	// StrengthCompany is the brand that the company behind a certificate is best known
	// for. It is a hint for hardware that nothing else tells about, and never renews
	// a choice.
	StrengthCompany Strength = "company"
)

func (s Strength) known() bool {
	return s == StrengthObserved || s == StrengthHint || s == StrengthPrivate || s == StrengthVendor ||
		s == StrengthCompany || s == StrengthDevice || s == StrengthReported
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
	ReportedModel string
	// ReportedFamily is the catalog family matched by this same structured reply.
	ReportedFamily string
	// PackageSource is where the software was packaged, "" for its own vendor.
	PackageSource string
	Source        string
	AdapterSeen   time.Time  // set for a name supported by the adapter
	Appliance     *Appliance // corroborated maker without a catalog product
	// Service separates independent observations of one source, such as
	// multiple advertised services or products in the current PTR set.
	Service    string
	Strength   Strength
	ObservedAt time.Time
}

// PortState is when a port was last found open and closed. The zero time means
// never. Reports from a port count as finding it open without being listed here,
// except those about a virtual host, which is no listener.
type PortState struct {
	Endpoint
	Period             int64 // of the address
	OpenedAt, ClosedAt time.Time
}

// Resolution is the outcome for one host.
type Resolution struct {
	Identity HostIdentity
	// States has the state of each decision except revocations. A decision is live
	// if none of the decisions in the input ends it.
	States map[string]DecisionState
}

// Resolve gives the identity of a host at a time. Later reports don't count.
func (r *Resolver) Resolve(in *ResolverInput, at time.Time) Resolution {
	v := r.newView(in, at)
	subjects := v.softwareSubjects()
	software := make([]SoftwareAnswer, 0, len(subjects))
	for _, s := range subjects {
		software = append(software, v.answer(s).software())
	}
	return Resolution{
		Identity: HostIdentity{
			Hardware: v.hardware.Answer,
			OS:       v.system(),
			Software: software,
		},
		States: v.states,
	}
}

// DetectedOS is the answer about the OS without the operator's pins, but without
// rejected ones too. The OS can be confirmed only if the answer is accepted and
// the requested family or firmware matches.
func (r *Resolver) DetectedOS(in *ResolverInput, at time.Time) OSAnswer {
	return r.detected(in, at).OS
}

func (r *Resolver) detected(in *ResolverInput, at time.Time) HostIdentity {
	v := r.newView(in, at)
	system := subject{kind: productcatalog.OS, scope: HostScope()}
	if k := v.known(system); len(k.answers) > 0 {
		k.answers = nil
		v.os = nil
	}
	return HostIdentity{Hardware: v.hardware.Answer, OS: v.system()}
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
}

// view is the input of one host, reduced to what counts at a time.
type view struct {
	*Resolver
	at            time.Time
	host          HostFacts
	ports         map[Endpoint]PortState
	subjects      map[subject]*knowledge
	states        map[string]DecisionState
	hardware      *answered
	os            *answered
	guess         *ObservedItem
	fullOS        bool
	applicability string
}

func (r *Resolver) newView(in *ResolverInput, at time.Time) *view {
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
	reports := v.filterOSGuesses()
	// A guess checked against a device model must not then determine
	// whether we trust that same model. Only an independently resolved
	// OS can corroborate a virtual adapter.
	if in.GuestCheck != nil {
		v.os = v.answer(subject{kind: productcatalog.OS, scope: HostScope()})
		if v.os.State == AnswerAccepted && (v.hardware == nil || v.os.Evidence.Source != NmapSource) {
			signals := *in.GuestCheck
			signals.OSFamily = v.os.release.Family
			if devicetype.ClassifyHardware(signals).Hardware == devicetype.Virtual {
				v.host.Virtual = true
				v.hardware = nil // Reweigh any model used to rule out a mobile OS.
			}
		}
	}
	v.resolveHardware()
	v.applicability = v.osApplicability()
	if v.applicability == OSEmbedded {
		k := v.known(subject{kind: productcatalog.OS, scope: HostScope()})
		if reports != nil {
			k.reports = reports
		}
		k.reports = slices.DeleteFunc(k.reports, func(r *Report) bool {
			return r.Guess != nil || r.Target == (Target{})
		})
		v.os = nil
	}
	// Descriptions are for display only. They cannot validate an OS.
	if !v.host.ClusterAddress && v.hardware.State == AnswerUnidentified {
		description := in.HardwareDescription
		if v.host.PhysicalCandidate() && in.HardwareMaker != "" {
			description = strings.TrimSuffix(in.HardwareMaker+" · "+description, " · ")
		}
		v.hardware.Description = nullable(description)
	}
	return v
}

// Mobile fingerprints need the hardware answer while they are being
// checked. Other fingerprints leave it until the guest check is complete.
func (v *view) resolveHardware() {
	if v.hardware != nil {
		return
	}
	s := subject{kind: productcatalog.Hardware, scope: HostScope()}
	k := v.known(s)
	// A mobile guess may be ruled out by this answer. Keep the original
	// reports in case independent evidence then establishes a guest.
	raw := k.reports
	k.reports = make([]*Report, 0, len(raw))
	for _, report := range raw {
		r := *report
		if v.weigh(&r) {
			k.reports = append(k.reports, &r)
		}
	}
	v.hardware = v.answer(s)
	k.reports = raw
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

// addReports keeps the newest report of each source on each endpoint and advertised
// service, for software of each product there, unless its port closed since.
func (v *view) addReports(reports []Report) {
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
		if report.Port != 0 && report.VirtualHost == "" {
			v.addPort(PortState{Endpoint: report.Endpoint, OpenedAt: report.ObservedAt})
		}
		current = append(current, &report)
	}
	type reporter struct {
		source, service string
		subject
		Endpoint
	}
	by := func(r *Report) reporter { return reporter{r.Source, r.Service, subjectOf(r), r.Endpoint} }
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
			k.reports = append(k.reports, r)
		}
	}
}

// Hardware reports need the result of the guest check before weighing.
func (v *view) includeReport(r *Report) bool {
	return r.Kind == productcatalog.Hardware || v.weigh(r)
}

// weigh settles the strength of a report. It is false if the report says nothing.
func (v *view) weigh(r *Report) bool {
	if r.Strength == StrengthDevice || r.Strength == StrengthReported {
		return v.weighDevice(r)
	}
	if r.Guess != nil && v.fresh(r.ObservedAt) {
		v.guess = r.Guess
	}
	if r.Strength == StrengthVendor {
		if r.Target.ProductID == "" || !v.host.PhysicalCandidate() {
			return false
		}
		r.Strength = StrengthHint
	}
	if r.Kind == productcatalog.Software && r.Port == 0 {
		return false
	}
	if r.Target.key() == (Target{}) {
		return r.Kind == productcatalog.OS && r.Strength == StrengthObserved && r.Release.Family != ""
	}
	hint := r.Strength == StrengthHint || r.Strength == StrengthCompany
	return !hint || !v.Products.product(r.Kind, r.Target).Overridden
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
	p := v.Products.product(productcatalog.Hardware, r.Target)
	if p.Name == "" || p.Private || p.Overridden {
		return false
	}
	r.Strength = StrengthObserved
	if !v.host.PhysicalCandidate() || !r.AdapterSeen.IsZero() && !v.currentAdapter(r.AdapterSeen) {
		r.Strength, r.AdapterSeen = StrengthHint, time.Time{}
	}
	return true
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
		strings.Compare(a.Release.Family, b.Release.Family), a.AdapterSeen.Compare(b.AdapterSeen))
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
