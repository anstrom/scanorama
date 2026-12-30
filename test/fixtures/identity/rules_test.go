package identityfixture

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/osfamily"
)

const (
	// evidenceWindow matches identity.Policy.ObservationWindow.
	evidenceWindow = 30 * 24 * time.Hour
	// roleDelay is how long an inferred role may outlive its evidence.
	roleDelay = time.Hour

	hardware = "hardware"
	software = "software"
	osKind   = "os"

	selectAction = "select"
	rejectAction = "reject"
	noCredential = "none"
	unknown      = "unknown"
	revokeAction = "revoke"

	unidentified = "unidentified"
	accepted     = "accepted"
	suggested    = "suggested"
	disputed     = "disputed"
	operator     = "operator"
	private      = "private"
	fresh        = "fresh"
	stale        = "stale"
	live         = "live"
	inactive     = "inactive"
	superseded   = "superseded"
	revoked      = "revoked"
	available    = "available"
	notAssessed  = "not-assessed"
	needsReview  = "needs-review"

	hostScope     = "host"
	endpointScope = "endpoint"
)

// log replays the events of an example and works out the answers from the rules
// in docs/PRODUCT_INVENTORY.md.
type log struct {
	set       *Set
	hosts     map[string]*hostState
	periods   map[string]bool
	last      time.Time
	decisions []*logged // oldest first
}

// hostState is a host and the period in which it has its address, nil without one.
type hostState struct {
	Host
	held *period
}

// period is the time in which one host has an address. It holds the reports that
// were collected in it, so they end with it and survive a merge with the address.
type period struct {
	name, address string
	since         time.Time
	floating      bool
	reports       []*Event // observe and advertise
	ports         []*Event // open, close and observations of a port
}

// logged is a decision, or an OS pin or reset, which is recorded as one. The
// state is empty for a revocation.
type logged struct {
	Decision
	family, id, host, state string
	at                      time.Time
	confirmed               bool
}

func (s *Set) newLog(hosts []Host) (*log, error) {
	l := &log{set: s, hosts: make(map[string]*hostState), periods: make(map[string]bool)}
	for _, h := range hosts {
		if h.ID == "" || l.hosts[h.ID] != nil || !documentation(h.Address) || !oneOf(h.Form, "physical", "virtual") {
			return nil, fmt.Errorf("host %q needs its own ID, a documentation address and a form", h.ID)
		}
		if h.Role != nil && (h.Role.Source == "inferred") != (h.Role.From != "") {
			return nil, fmt.Errorf("host %q: an inferred role, and no other, names its evidence", h.ID)
		}
		held, err := l.start(period{name: h.Period, address: canonicalAddress(h.Address), floating: h.VirtualAddress})
		if err != nil {
			return nil, err
		}
		l.hosts[h.ID] = &hostState{h, held}
	}
	return l, nil
}

// start begins a period of an address that no host has.
func (l *log) start(p period) (*period, error) {
	for _, h := range l.hosts {
		if h.has(p.address) {
			return nil, fmt.Errorf("a host still has %s", p.address)
		}
	}
	if p.name != "" && l.periods[p.name] {
		return nil, fmt.Errorf("period %q is repeated", p.name)
	}
	l.periods[p.name] = true
	return &p, nil
}

func (h *hostState) has(address string) bool { return h.held != nil && h.held.address == address }

func canonicalAddress(address string) string {
	if ip, err := netip.ParseAddr(address); err == nil {
		return ip.Unmap().String()
	}
	return address
}

// canonical is the one form of equivalent scopes, as in identity.subjectKey.
func (s *Scope) canonical() Scope {
	return Scope{s.Type, canonicalAddress(s.Address), strings.ToLower(s.Transport), s.Port,
		strings.TrimSuffix(strings.ToLower(s.VirtualHost), ".")}
}

func (l *log) apply(event *Event) error {
	copied := *event
	e, h := &copied, l.hosts[event.Host]
	if e.At.IsZero() || e.At.Before(l.last) || h == nil {
		return errors.New("event is out of order or names no host")
	}
	l.last = e.At
	scope := e.endpoint()
	scope = scope.canonical()
	e.Address, e.Transport, e.VirtualHost = scope.Address, scope.Transport, scope.VirtualHost
	if !oneOf(e.Type, "decide", "pin_os", "reset_os") && !documentation(e.Address) {
		return fmt.Errorf("%q is not a documentation address", e.Address)
	}
	switch e.Type {
	case "observe":
		if err := l.validateReport(e); err != nil {
			return err
		}
		return l.collect(h, e)
	case "advertise":
		if e.Service == nil || e.Service.Type == "" || e.Service.Port == 0 || e.ObservedAt == nil {
			return errors.New("advertise needs a service and its time")
		}
		return l.collect(h, e)
	case "open", "close":
		if !scope.listener() || e.ObservedAt == nil || e.ObservedAt.After(e.At) {
			return errors.New("open and close need an endpoint and the time it was observed")
		}
		return l.collect(h, e)
	case "decide":
		if e.Decision == nil {
			return errors.New("decide needs a decision")
		}
		d, err := l.set.normalize(*e.Decision)
		if err != nil {
			return err
		}
		return l.record(&logged{Decision: *d, id: e.ID, host: h.ID, at: e.At})
	case "pin_os", "reset_os":
		if e.OS == nil || e.OS.Automatic != (e.Type == "reset_os") {
			return errors.New("an OS change needs the body of its request")
		}
		return l.setOS(h, e.ID, e.OS, e.At)
	case "retire":
		if !h.has(e.Address) {
			return fmt.Errorf("the host does not have %s", e.Address)
		}
		h.held = nil
	case "assign":
		held, err := l.start(period{name: e.Period, address: e.Address, since: e.At, floating: e.Floating})
		if err != nil {
			return err
		}
		h.held = held
	case "merge":
		return l.merge(h, e)
	default:
		return fmt.Errorf("unknown event %q", e.Type)
	}
	return nil
}

// collect stores a report in the period it belongs to, if the host still has the
// address. Without a named period, the time must lie after the start of it.
func (l *log) collect(h *hostState, e *Event) error {
	if e.Period != "" && !l.periods[e.Period] {
		return fmt.Errorf("no period %q", e.Period)
	}
	p := h.held
	if !h.has(e.Address) || e.Period != "" && e.Period != p.name || e.Period == "" && !e.ObservedAt.After(p.since) {
		return nil
	}
	if e.ObservedAt.Before(p.since) {
		return fmt.Errorf("the report is older than period %q", e.Period)
	}
	if e.Port != 0 {
		p.ports = append(p.ports, e)
	}
	if oneOf(e.Type, "open", "close") {
		return nil
	}
	if slices.ContainsFunc(p.reports, func(o *Event) bool {
		return e.Kind != "" && o.Kind == e.Kind && o.ObservedAt.Equal(*e.ObservedAt) && (e.ID == "" || o.ID == e.ID)
	}) {
		return errors.New("observations of the same time need different IDs")
	}
	p.reports = append(p.reports, e)
	return nil
}

// merge joins the decisions. The surviving address keeps its period with all its
// reports, whichever host had it, and the other period ends.
func (l *log) merge(target *hostState, e *Event) error {
	source := l.hosts[e.SourceHost]
	if source == nil || source == target || !target.has(e.Address) && !source.has(e.Address) {
		return errors.New("merge needs another host and keeps the address of one of them")
	}
	if source.has(e.Address) {
		target.held = source.held
	}
	for _, d := range l.decisions {
		if d.host == source.ID {
			d.host = target.ID
		}
	}
	delete(l.hosts, source.ID)
	return nil
}

var errStaleOS = refuse(http.StatusConflict, "the host has no single detected OS to confirm, or another one")

// setOS records a pin, which replaces every live pin of the host, or a reset,
// which undoes them. A reset without a pin stores nothing.
func (l *log) setOS(h *hostState, id string, body *OS, at time.Time) error {
	var pins []string
	manual := false
	for _, d := range l.decisions {
		if d.state == live && d.host == h.ID && d.Kind == osKind && d.Action == selectAction {
			pins, manual = append(pins, d.id), manual || !d.confirmed
		}
	}
	if body.Automatic {
		if *body != (OS{Automatic: true}) {
			return refuse(http.StatusBadRequest, "a reset takes nothing else")
		}
		if len(pins) == 0 && id == "" {
			return nil
		}
		return l.record(&logged{Decision: Decision{Action: revokeAction, Supersedes: pins}, id: id, host: h.ID, at: at})
	}
	os := *body
	switch {
	case body.Confirm && body.Reason != "":
		return refuse(http.StatusBadRequest, "a confirmation takes no reason")
	case body.Confirm:
		seen := l.detected(h, at)
		shown := OS{Family: seen.family, Version: seen.Version, Confirm: true}
		if seen.Label != nil {
			shown.Name = *seen.Label
		}
		if manual || seen.State != accepted || seen.family == "" || os != shown {
			return errStaleOS
		}
	default:
		// As in services.normalizeManualOS.
		family, known := osfamily.Known(body.Family)
		if !known {
			return refuse(http.StatusBadRequest, "unknown OS family "+body.Family)
		}
		os.Family, os.Name, os.Version = family, strings.TrimSpace(body.Name), strings.TrimSpace(body.Version)
	}
	d := Decision{
		Action: selectAction, Kind: osKind, Scope: &Scope{Type: hostScope}, Version: os.Version, Reason: os.Reason,
		Label: optional(os.Name),
	}
	for product, p := range l.set.Products {
		if p.Kind == osKind && p.Name == os.Name {
			d.ProductID, d.Label = &product, nil
		}
	}
	d.Supersedes, _ = l.conflict(h.ID, &d)
	return l.record(&logged{
		Decision: d, family: os.Family, id: id, host: h.ID, at: at, confirmed: os.Confirm,
	})
}

// detected is what the OS answer would be without the pins: accepted only if the
// eligible detections agree.
func (l *log) detected(h *hostState, at time.Time) *result {
	var rejected []target
	for _, d := range l.decisions {
		if d.state == live && d.host == h.ID && d.Kind == osKind && d.Action == rejectAction {
			rejected = append(rejected, l.decided(d))
		}
	}
	a := newResult(Scope{Type: hostScope})
	l.observed(a, at, l.reports(h, osKind), nil, rejected)
	return a
}

// record stores a decision. A refusal is what the server answers. Any other error
// is a mistake in the example.
func (l *log) record(n *logged) error {
	if n.Scope != nil && n.Scope.Type == endpointScope && !l.hosts[n.host].has(n.Scope.Address) {
		return refuse(http.StatusBadRequest, "the host does not have address "+n.Scope.Address)
	}
	current, conflict := l.conflict(n.host, &n.Decision)
	if conflict {
		return &refusal{status: http.StatusConflict, current: current,
			reason: fmt.Sprintf("supersedes %v, live decisions are %v", n.Supersedes, current)}
	}
	if n.id == "" || slices.ContainsFunc(l.decisions, func(d *logged) bool { return d.id == n.id }) {
		return fmt.Errorf("decision %q needs an ID of its own", n.id)
	}
	named, ended := make([]string, 0), superseded
	if n.Action == revokeAction {
		ended = revoked
	} else {
		n.state = live
	}
	for _, old := range l.decisions {
		if slices.Contains(n.Supersedes, old.id) {
			old.state, named = ended, append(named, old.id)
		}
	}
	n.Supersedes = named
	l.decisions = append(l.decisions, n)
	slices.SortFunc(l.decisions, func(a, b *logged) int {
		return cmp.Or(a.at.Compare(b.at), strings.Compare(a.id, b.id))
	})
	return nil
}

// conflict returns the live decisions that d affects, and whether d names any
// other set. A revocation may name some of them, but only live ones.
func (l *log) conflict(host string, d *Decision) (current []string, conflict bool) {
	current = make([]string, 0)
	replaced := []*Decision{d}
	if d.Action == revokeAction {
		replaced = nil
		for _, old := range l.decisions {
			if old.host == host && old.Action != revokeAction && slices.Contains(d.Supersedes, old.id) {
				replaced = append(replaced, &old.Decision)
			}
		}
	}
	for _, old := range l.decisions {
		if old.state == live && old.host == host &&
			slices.ContainsFunc(replaced, func(r *Decision) bool { return affects(r, &old.Decision) }) {
			current = append(current, old.id)
		}
	}
	if d.Action == revokeAction {
		return current, len(d.Supersedes) == 0 ||
			slices.ContainsFunc(d.Supersedes, func(id string) bool { return !slices.Contains(current, id) })
	}
	return current, !slices.Equal(sorted(current), sorted(d.Supersedes))
}

// history lists the decisions of a host, newest first.
func (l *log) history(h *hostState) []HistoryEntry {
	out := make([]HistoryEntry, 0)
	for _, d := range slices.Backward(l.decisions) {
		if d.host != h.ID {
			continue
		}
		e := HistoryEntry{ID: d.id, Action: d.Action, Reason: d.Reason, DecidedAt: d.at, Supersedes: d.Supersedes,
			State: optional(d.state)}
		if d.state == live && h.suspended(d) {
			e.State = optional(inactive)
		}
		if d.Action != revokeAction {
			t := l.decided(d)
			e.Kind, e.Scope, e.ProductID, e.Label = &d.Kind, d.Scope, optional(t.id), optional(t.label)
			e.Family, e.Version = optional(d.family), optional(d.Version)
			e.Edition, e.Build = optional(d.Edition), optional(d.Build)
		}
		out = append(out, e)
	}
	return out
}

// role recomputes an inferred device type from the evidence it came from. Neither
// decisions nor other reports keep it.
func (l *log) role(h *hostState, at time.Time) (*Role, error) {
	switch {
	case h.Role == nil:
		return nil, nil
	case h.Role.Source != "inferred":
		return &h.Role.Role, nil
	}
	expiring := false
	for _, r := range l.reports(h, hardware) {
		if r.Source != h.Role.From {
			continue
		}
		if isFresh(at, *r.ObservedAt) {
			return &h.Role.Role, nil
		}
		expiring = expiring || at.Before(r.ObservedAt.Add(evidenceWindow+roleDelay))
	}
	if expiring {
		return nil, errors.New("the role may still change at this time")
	}
	return &Role{unknown, h.Role.Source}, nil
}

func (h *hostState) services(at time.Time) []Service {
	if h.held == nil {
		return nil
	}
	var out []Service
	for _, r := range h.held.reports {
		if r.Type == "advertise" && isFresh(at, *r.ObservedAt) {
			out = append(out, *r.Service)
		}
	}
	return out
}

func isFresh(at, observed time.Time) bool { return at.Sub(observed) < evidenceWindow }

// closed reports whether the port of a report closed since.
func (p *period) closed(r *Event) bool {
	return slices.ContainsFunc(p.ports, func(e *Event) bool {
		return e.Type == "close" && e.sameListener(r) && !r.ObservedAt.After(*e.ObservedAt)
	})
}

// suspended reports whether a decision is about an address the host does not
// have, or a port whose newest report says that it is closed. Closing wins over
// opening at the same time. A port without a report counts as open.
func (h *hostState) suspended(d *logged) bool {
	if d.Kind != software {
		return false
	}
	if !h.has(d.Scope.Address) {
		return true
	}
	port := Event{Address: d.Scope.Address, Transport: d.Scope.Transport, Port: d.Scope.Port}
	open, newest := true, time.Time{}
	for _, e := range h.held.ports {
		if e.sameListener(&port) &&
			(e.ObservedAt.After(newest) || e.Type == "close" && e.ObservedAt.Equal(newest)) {
			open, newest = e.Type != "close", *e.ObservedAt
		}
	}
	return !open
}

func (e *Event) sameListener(o *Event) bool {
	return e.Address == o.Address && e.Transport == o.Transport && e.Port == o.Port
}

// newer orders the reports of one source by time and then by ID.
func (e *Event) newer(o *Event) bool {
	return cmp.Or(e.ObservedAt.Compare(*o.ObservedAt), strings.Compare(e.ID, o.ID)) > 0
}

// later orders the reports of different sources. An ID says nothing between them,
// so the name of the source decides which of two equal ones is shown.
func (e *Event) later(o *Event) bool {
	return cmp.Or(e.ObservedAt.Compare(*o.ObservedAt), strings.Compare(o.Source, e.Source)) > 0
}

func (e *Event) endpoint() Scope {
	return Scope{endpointScope, e.Address, e.Transport, e.Port, e.VirtualHost}
}

// target is a product or, outside the catalog, a label. An OS without a name has
// just its family, which is empty for all others.
type target struct{ id, label, family string }

func (l *log) target(id *string, label string) target {
	if id != nil && *id != "" {
		return target{id: *id, label: l.set.Products[*id].Name}
	}
	return target{label: label}
}

func (l *log) decided(d *logged) target {
	switch {
	case d.Label != nil:
		return target{label: *d.Label}
	case d.ProductID == nil:
		return target{family: d.family}
	}
	return l.target(d.ProductID, "")
}

func (t target) same(u target) bool {
	return t.id == u.id && t.family == u.family &&
		(t.id != "" || strings.EqualFold(strings.TrimSpace(t.label), strings.TrimSpace(u.label)))
}

func (t target) in(list []target) bool { return slices.ContainsFunc(list, t.same) }

// report is evidence that still counts for one subject. Its level is the
// strength it has there.
type report struct {
	target
	*Event
	level string
}

// evidence never names a private rule.
func (r *report) evidence(at time.Time) Evidence {
	if r.level == private {
		return evidenceAt(at, *r.ObservedAt, private)
	}
	return evidenceAt(at, *r.ObservedAt, r.Source)
}

func evidenceAt(at, observed time.Time, source string) Evidence {
	if isFresh(at, observed) {
		return Evidence{fresh, observed, source}
	}
	return Evidence{stale, observed, source}
}

// reports returns the newest report of each source on each endpoint, for
// software also of each product, if it still counts. An adapter vendor that a
// reviewed hint maps to a product is a hint, but not for an adapter the host may
// share or emulate. A bare one says nothing about hardware, but like any other
// report it replaces the earlier ones of its source.
func (l *log) reports(h *hostState, kind string) []*report {
	newest := make(map[Event]int)
	out := make([]*report, 0)
	if h.held == nil {
		return out
	}
	for _, e := range h.held.reports {
		if e.Kind != kind || h.held.closed(e) {
			continue
		}
		r := &report{l.target(&e.ProductID, e.Label), e, e.Strength}
		if e.Label == "" {
			r.target = target{family: e.Family}
		}
		if e.Strength == "vendor" {
			r.level = "hint"
		}
		key := Event{
			Source: e.Source, Address: e.Address, Transport: e.Transport, Port: e.Port, VirtualHost: e.VirtualHost,
		}
		if kind == software {
			key.ProductID, key.Label = r.id, strings.ToLower(r.label)
		}
		if i, seen := newest[key]; !seen {
			newest[key] = len(out)
			out = append(out, r)
		} else if e.newer(out[i].Event) {
			out[i] = r
		}
	}
	return slices.DeleteFunc(out, func(r *report) bool {
		return r.Strength == "vendor" && (r.id == "" || h.held.floating || h.Form != "physical")
	})
}

// identity works out the whole identity object of a host.
func (l *log) identity(h *hostState, at time.Time) Identity {
	want := Identity{Software: make([]SoftwareAnswer, 0)}
	want.Hardware = l.answer(h, at, hardware, Scope{Type: hostScope}, nil).Answer
	system := l.answer(h, at, osKind, Scope{Type: hostScope}, nil)
	want.OS = OSAnswer{system.Answer, optional(system.family), optional(system.Version), system.stated}
	type entry struct {
		scope Scope
		target
	}
	var entries []entry
	add := func(scope Scope, t target) {
		if !slices.ContainsFunc(entries, func(e entry) bool { return e.scope == scope && e.same(t) }) {
			entries = append(entries, entry{scope, t})
		}
	}
	for _, r := range l.reports(h, software) {
		if isFresh(at, *r.ObservedAt) {
			add(r.endpoint(), r.target)
		}
	}
	for _, d := range l.decisions {
		if d.state == live && d.host == h.ID && d.Kind == software && !h.suspended(d) {
			add(*d.Scope, l.decided(d))
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.scope.Address, b.scope.Address),
			strings.Compare(a.scope.Transport, b.scope.Transport), cmp.Compare(a.scope.Port, b.scope.Port),
			strings.Compare(a.scope.VirtualHost, b.scope.VirtualHost),
			strings.Compare(strings.ToLower(a.label), strings.ToLower(b.label)), strings.Compare(a.id, b.id))
	})
	for i := range entries {
		a := l.answer(h, at, software, entries[i].scope, &entries[i].target)
		want.Software = append(want.Software, SoftwareAnswer{
			a.Answer, optional(a.Version), optional(a.Edition), optional(a.Build), a.stated,
		})
	}
	want.Hardware.show(nil, nil)
	want.OS.show(want.OS.Family, want.OS.Version)
	for i := range want.Software {
		want.Software[i].show(nil, nil)
	}
	slices.SortStableFunc(want.Software, func(a, b SoftwareAnswer) int {
		if a.State == b.State {
			return 0
		}
		if a.State == accepted {
			return -1
		}
		return 1
	})
	return want
}

// release holds what an operator or a report says about a product besides its
// name. An empty value is not stated.
type release struct{ family, Version, Edition, Build string }

var detailNames = []string{"family", "version", "edition", "build"}

func (r *release) details() []*string { return []*string{&r.family, &r.Version, &r.Edition, &r.Build} }

func (d *logged) release() *release { return &release{d.family, d.Version, d.Edition, d.Build} }

func (r *report) release() *release { return &release{r.Family, r.Version, r.Edition, r.Build} }

// newestRelease takes the details from the newest reports of one product. If
// several have the same time and differ in a detail, it stays empty.
func newestRelease(reports []*report) release {
	var out release
	var differs [4]bool
	for _, r := range reports {
		if slices.ContainsFunc(reports, func(o *report) bool { return o.ObservedAt.After(*r.ObservedAt) }) {
			continue
		}
		for n, value := range r.release().details() {
			known := out.details()[n]
			differs[n] = differs[n] || *value != "" && *known != "" && *value != *known
			*known = max(*known, *value)
		}
	}
	for n, value := range out.details() {
		if differs[n] {
			*value = ""
		}
	}
	return out
}

type result struct {
	Answer
	release
	stated []string
}

func newResult(scope Scope) *result {
	a := &result{stated: make([]string, 0)}
	a.State, a.Scope, a.Support, a.SuggestionState = unidentified, scope, notAssessed, "empty"
	a.DecisionIDs, a.Choices = make([]string, 0), make([]Choice, 0)
	a.Suggestions, a.Rejected = make([]Suggestion, 0), make([]Rejection, 0)
	return a
}

// answer applies the rules to one subject. only limits software to one product.
func (l *log) answer(h *hostState, at time.Time, kind string, scope Scope, only *target) *result {
	a := newResult(scope)
	reports := slices.DeleteFunc(l.reports(h, kind), func(r *report) bool {
		return only != nil && (r.endpoint() != scope || !r.same(*only))
	})
	var answers []*logged
	var rejected, chosen []target
	for _, d := range l.decisions {
		if d.state != live || d.host != h.ID || d.Kind != kind || *d.Scope != scope || h.suspended(d) {
			continue
		}
		t := l.decided(d)
		switch {
		case only != nil && !t.same(*only):
			continue
		case d.Action == rejectAction:
			rejected = append(rejected, t)
			a.Rejected = append(a.Rejected, Rejection{optional(t.id), t.label, d.id})
			continue
		case d.Action == selectAction:
			chosen = append(chosen, t)
		default:
			a.SuggestionState = "hidden"
		}
		answers = append(answers, d)
		a.DecisionIDs = append(a.DecisionIDs, d.id)
	}
	switch {
	case len(answers) == 0:
	case differ(answers, chosen, rejected):
		a.State = disputed
		for _, d := range answers {
			c := Choice{State: d.Action, DecisionID: d.id, Family: optional(d.family),
				Version: optional(d.Version), Edition: optional(d.Edition), Build: optional(d.Build)}
			if d.Action == selectAction {
				t := l.decided(d)
				c.State, c.ProductID, c.Label = accepted, optional(t.id), optional(t.label)
			}
			a.Choices = append(a.Choices, c)
		}
	case len(chosen) == 0:
		a.State, a.Source = answers[0].Action, optional(operator)
	default:
		l.accept(a, at, chosen[0], answers, reports)
	}
	// Unknown hides suggestions even when another choice disputes it.
	if a.SuggestionState != "hidden" {
		l.observed(a, at, reports, chosen, rejected)
	}
	return a
}

// differ reports whether live answers contradict each other or a rejection. A
// detail that one of them does not state is no contradiction.
func differ(answers []*logged, chosen, rejected []target) bool {
	var all release
	for _, d := range answers {
		if d.Action != answers[0].Action {
			return true
		}
		for n, value := range d.release().details() {
			known := all.details()[n]
			if *value != "" && *known != "" && *value != *known {
				return true
			}
			*known = max(*known, *value)
		}
	}
	return slices.ContainsFunc(chosen, func(t target) bool { return !t.same(chosen[0]) || t.in(rejected) })
}

// accept fills in an operator's answer. Its evidence is the newest of the
// decisions and the reports of the same target, except that a private rule never
// renews a catalog product. Only observations say anything about the release. The
// newest one that agrees with every stated detail fills in the others, and one
// that contradicts an earlier statement asks for a review.
func (l *log) accept(a *result, at time.Time, t target, answers []*logged, reports []*report) {
	a.State, a.Source, a.ProductID, a.Label = accepted, optional(operator), optional(t.id), optional(t.label)
	var statedAt [4]time.Time
	for _, d := range answers {
		for n, value := range d.release().details() {
			if *value != "" {
				*a.details()[n], statedAt[n] = *value, d.at
			}
		}
	}
	for n, name := range detailNames {
		if !statedAt[n].IsZero() {
			a.stated = append(a.stated, name)
		}
	}
	review := false
	var support *report
	var details []*report
	for _, r := range reports {
		if !r.same(t) || r.level == private && l.set.Products[t.id].Origin == "bundled" {
			continue
		}
		if support == nil || r.later(support.Event) {
			support = r
		}
		if r.level != "observed" || !isFresh(at, *r.ObservedAt) {
			continue
		}
		agrees := true
		for n, value := range r.release().details() {
			if *value != "" && !statedAt[n].IsZero() && *value != *a.details()[n] {
				agrees = false
				review = review || r.ObservedAt.After(statedAt[n])
			}
		}
		if agrees {
			details = append(details, r)
		}
	}
	observed := newestRelease(details)
	for n, value := range observed.details() {
		if statedAt[n].IsZero() {
			*a.details()[n] = *value
		}
	}
	evidence := evidenceAt(at, answers[len(answers)-1].at, operator)
	if support != nil && support.ObservedAt.After(evidence.ObservedAt) {
		evidence = support.evidence(at)
	}
	a.Evidence, a.Support = &evidence, l.support(t, evidence.State)
	if review && a.Support != notAssessed {
		a.Support = needsReview
	}
}

func (l *log) support(t target, evidence string) string {
	p, listed := l.set.Products[t.id]
	switch {
	case !listed || p.Origin == private:
		return notAssessed
	case evidence == stale:
		return needsReview
	case p.Support == nil:
		return unknown
	}
	return *p.Support
}

// observed accepts what the observations agree on if the operator has no answer,
// and then suggests what the strongest other reports agree on. Just the family of
// an OS is nothing to suggest.
func (l *log) observed(a *result, at time.Time, reports []*report, chosen, rejected []target) {
	for _, strength := range []string{"observed", "hint", private} {
		var found []*report
		for _, r := range reports {
			skip := r.in(rejected) || r.in(chosen) || r.family != "" && len(chosen) != 0 ||
				slices.ContainsFunc(chosen, func(t target) bool { return l.above(r.target, t) })
			matches := r.level == strength || strength == "observed" && r.level == "reported"
			if matches && isFresh(at, *r.ObservedAt) && !skip {
				found = append(found, r)
			}
		}
		// A family agrees with its own models, and an OS family with an OS of it.
		all := slices.Clone(found)
		found = slices.DeleteFunc(found, func(r *report) bool {
			return slices.ContainsFunc(all, func(o *report) bool {
				return l.above(r.target, o.target) ||
					r.family != "" && o.family == "" && oneOf(o.Family, "", r.family)
			})
		})
		if len(found) == 0 {
			continue
		}
		newest := found[0]
		for _, r := range found {
			if !r.same(newest.target) {
				l.conflictingReports(a, at, found, strength)
				return
			}
			if r.later(newest.Event) {
				newest = r
			}
		}
		evidence := newest.evidence(at)
		if newest.level == "reported" {
			if a.State == unidentified {
				a.State, a.Label, a.Evidence = "reported", optional(newest.label), &evidence
			}
			continue
		}
		if strength == "observed" && a.State == unidentified {
			a.State, a.Source = accepted, optional("observed")
			a.ProductID, a.Label = optional(newest.id), optional(newest.label)
			a.release = newestRelease(found)
			a.Evidence, a.Support = &evidence, l.support(newest.target, fresh)
			chosen = append(chosen, newest.target)
			continue
		}
		a.SuggestionState = available
		a.Suggestions = append(a.Suggestions, Suggestion{optional(newest.Family), optional(newest.id),
			newest.label, strength, evidence,
			a.State == accepted && l.above(chosen[0], newest.target)})
		return
	}
}

// The conflict examples each have two independent reports, one per
// candidate. Check the shared parent and the order of both alternatives.
func (l *log) conflictingReports(a *result, at time.Time, pair []*report, strength string) {
	a.SuggestionState = "conflicting"
	slices.SortFunc(pair, func(x, y *report) int {
		return cmp.Or(y.ObservedAt.Compare(*x.ObservedAt), strings.Compare(x.Source, y.Source))
	})
	first := pair[0]
	if parent := l.set.Products[first.id].Parent; parent != nil && l.above(target{id: *parent}, pair[1].target) {
		a.Suggestions = append(a.Suggestions, Suggestion{optional(first.Family), parent, l.set.Products[*parent].Name,
			strength, first.evidence(at), false})
	}
	for _, r := range pair {
		if r.level == "reported" && strings.ContainsAny(r.label, "<>") {
			continue
		}
		a.Suggestions = append(a.Suggestions, Suggestion{optional(r.Family), optional(r.id), cmp.Or(r.label, r.family),
			strength, r.evidence(at), false})
	}
}

// above reports whether t is a family that contains product.
func (l *log) above(t, product target) bool {
	for p := l.set.Products[product.id].Parent; p != nil; p = l.set.Products[*p].Parent {
		if *p == t.id {
			return true
		}
	}
	return false
}

// affects reports whether d replaces old. An answer replaces the other answers
// of its slot and a rejection of its own target. A rejection replaces only
// decisions about its target.
func affects(d, old *Decision) bool {
	if d.Kind != old.Kind || !reflect.DeepEqual(d.Scope, old.Scope) {
		return false
	}
	return sameTarget(d, old) || d.Kind != software && d.Action != rejectAction && old.Action != rejectAction
}

func sameTarget(a, b *Decision) bool {
	switch {
	case a.ProductID != nil && b.ProductID != nil:
		return *a.ProductID == *b.ProductID
	case a.Label != nil && b.Label != nil:
		return strings.EqualFold(strings.TrimSpace(*a.Label), strings.TrimSpace(*b.Label))
	}
	return false
}

// Keep the wire examples independently checkable without importing the resolver.
func (a *Answer) show(family, version *string) {
	state, id, label, source, e := a.State, a.ProductID, a.Label, a.Source, a.Evidence
	switch state {
	case disputed:
		for _, c := range a.Choices {
			if c.Label != nil || c.Family != nil {
				id, label, family, source = c.ProductID, c.Label, c.Family, optional(operator)
			}
		}
	case unidentified:
		if len(a.Suggestions) > 0 {
			s := a.Suggestions[0]
			state, id, label, family, e = suggested, s.ProductID, &s.Label, s.Family, &s.Evidence
		}
	}
	if label == nil && family == nil {
		return
	}
	shown := &Shown{State: state, Target: &ShownTarget{id, label}, Family: family, Source: operator}
	if label != nil {
		shown.Label = *label
	} else {
		shown.Label = *family
	}
	if version != nil {
		shown.Label += " " + *version
	}
	if e != nil {
		shown.ObservedAt = &e.ObservedAt
		if source == nil || *source != operator {
			shown.Source = e.Source
		}
	}
	a.Shown = shown
}
