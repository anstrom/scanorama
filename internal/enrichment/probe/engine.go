// Package probe runs reviewed identification plugins against endpoints already
// observed by a local scan. Plugins build requests and decode replies. Only
// the runner selects destinations, performs I/O and attributes observations.
package probe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/anstrom/scanorama/internal/capability"
)

// State preserves the distinction between a reply and an unanswered UDP probe.
// Closed, filtered, unknown and unscanned ports are all ineligible.
type State uint8

const (
	Ineligible State = iota
	Open
	OpenOrFiltered
)

// Policy must recheck the host and exclusions after any queueing delay.
// It returns an opaque ownership snapshot immediately before each exchange.
// An empty snapshot or an error denies the request.
type Policy func(ctx context.Context, id uuid.UUID, address, mac string) (snapshot string, err error)

// Host is constructed from a successfully stored local scan result. PortState
// reads the actual report, including summarized ranges, without expanding it.
type Host struct {
	NetworkID          uuid.UUID
	ID                 uuid.UUID
	Address            netip.Addr
	MAC                string
	Evidence           Evidence
	PortState          func(Endpoint) State
	CanProbe           Policy
	ConfiguredNetworks []netip.Prefix
	OnlyPlugin         string
	Report             func(string)
}

// Target contains no handles to mutable inventory or network configuration.
type Target struct {
	Endpoint netip.AddrPort
	Protocol string
	MAC      string
	State    State
	// Read-only snapshot for filtering reported interfaces. It grants no probe access.
	ConfiguredNetworks []netip.Prefix
}

// ConfiguredAddress excludes subnet and broadcast addresses as well as
// addresses known only from local routes or explicit scan targets.
func (t Target) ConfiguredAddress(ip netip.Addr) bool {
	return unicastIPv4(ip, t.ConfiguredNetworks) &&
		slices.ContainsFunc(t.ConfiguredNetworks, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// Value names one reviewed capability. The engine supplies parser provenance.
type Value struct {
	Capability string
	Text       string
	Interfaces map[netip.Addr]string
}

// Evidence is a read-only view of current inventory. State describes the
// plugin's own endpoint in the local scan. Stored evidence can suggest a
// scan but cannot authorize a send.
type Evidence struct {
	State             State
	Role, Vendor      string
	ModelAnswered     bool
	ModelUserDecided  bool
	IgnoreReplyWait   bool
	Ports             []Endpoint
	Services, Banners []string
	Names             []string
	ServiceNames      map[Endpoint][]string // probed service names, products and server headers
	HTTPTitles        map[Endpoint][]string
	DeclinedAge       map[string]time.Duration // last unusable HTTP reply per source during this address period
	ReplyAge          map[string]time.Duration // last reply per source during this address period
	SoftwareDecisions map[Endpoint][]SoftwareDecision
}

// SoftwareDecision describes a live choice or rejection for a listener.
type SoftwareDecision struct {
	ProductID  string
	Rejected   bool
	HasVersion bool
}

// Endpoint distinguishes a TCP listener from a UDP port with the same number.
type Endpoint struct {
	Protocol string
	Port     uint16
}

// Plugin callbacks are trusted, concurrent Go code. Trigger is a pure
// predicate. Request and Decode must honor cancellation and perform no I/O.
type Plugin struct {
	ID          string
	Reason      string // plain description for the scan preview
	Name        string
	Description string // what the request sends and what its reply means
	// Exactly one transport. Only UDP accepts a request builder. IPP always
	// uses the engine-defined Get-Printer-Attributes operation.
	UDPPort, IPPPort  uint16
	HTTP              HTTPRequest
	AllowOpenFiltered bool
	HintTCPPorts      []uint16 // open TCP ports that can suggest this check during planning
	Capabilities      []string
	Trigger           func(Evidence) bool
	SkipReason        func(Evidence) string
	ReplySummary      func([]Value) string
	Request           func(context.Context, Target) ([]byte, error)
	Decode            func(context.Context, Target, []byte) ([]Value, error)
}

// Observation is exactly one reply. ObservedAt is the receive time, never
// the time at which a potentially slow writer completed.
type Observation struct {
	// Snapshot authorizes only this exchange. Never persist it as evidence.
	Snapshot   string
	NetworkID  uuid.UUID
	HostID     uuid.UUID
	Target     Target
	Source     string
	ObservedAt time.Time
	Facts      []capability.StoredFact
	Declined   bool // unusable HTTP reply with no identity evidence
}

// Writer must guard address ownership and MAC conflicts at write time. A
// rejected or unchanged observation returns false. Hosts can write concurrently.
// Errors must be safe to log and must not include observation values.
type Writer interface {
	WriteObservation(context.Context, Observation) (changed bool, err error)
}

// Limits apply across concurrent runs of one engine (Concurrency) and within
// each scan (per-host limits). One eligible plugin costs one attempt.
type Limits struct {
	Concurrency     int
	AttemptsPerHost int
	HostTimeout     time.Duration
	ProbeTimeout    time.Duration
	IPPTimeout      time.Duration // zero uses ProbeTimeout
}

type registered struct {
	Plugin
	outputs map[string]capability.Output
}

// Engine is immutable after registration. Share it across scans for the same
// inventory to bound the total number of active hosts.
type Engine struct {
	plugins []registered
	writer  Writer
	limits  Limits
	slots   chan struct{}
	sends   *rate.Limiter
}

var pluginID = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+)*$`)

// New validates the full registry before enabling any plugin. Declaration
// order determines which plugins have priority within the host budget.
func New(limits Limits, writer Writer, plugins ...Plugin) (*Engine, error) {
	if limits.Concurrency <= 0 || limits.AttemptsPerHost <= 0 || limits.HostTimeout <= 0 || limits.ProbeTimeout <= 0 ||
		limits.IPPTimeout < 0 {
		return nil, errors.New("probe limits must be positive")
	}
	if writer == nil {
		return nil, errors.New("missing observation writer")
	}
	e := &Engine{writer: writer, limits: limits, slots: make(chan struct{}, limits.Concurrency)}
	const sendsPerSecond = 8
	e.sends = rate.NewLimiter(sendsPerSecond, sendsPerSecond)
	seen := make(map[string]bool, len(plugins))
	for i := range plugins {
		p := &plugins[i]
		if seen[p.ID] {
			return nil, fmt.Errorf("duplicate probe plugin %q", p.ID)
		}
		seen[p.ID] = true
		r, err := register(p)
		if err != nil {
			return nil, err
		}
		e.plugins = append(e.plugins, r)
	}
	return e, nil
}

func register(p *Plugin) (registered, error) {
	if !pluginID.MatchString(p.ID) || !p.validTransport() ||
		p.Trigger == nil || p.Decode == nil || len(p.Capabilities) == 0 {
		return registered{}, fmt.Errorf("invalid probe plugin %q", p.ID)
	}
	if strings.TrimSpace(p.Description) == "" || strings.TrimSpace(p.Name) == "" {
		return registered{}, fmt.Errorf("probe plugin %q needs a name and description", p.ID)
	}
	return registerOutputs(p)
}

func (p *Plugin) validTransport() bool {
	switch {
	case p.UDPPort != 0:
		return p.IPPPort == 0 && p.HTTP == (HTTPRequest{}) && p.Request != nil
	case p.IPPPort != 0:
		return p.HTTP == (HTTPRequest{}) && p.Request == nil && !p.AllowOpenFiltered
	default:
		return p.HTTP.valid() && p.Request == nil && !p.AllowOpenFiltered
	}
}

func registerOutputs(p *Plugin) (registered, error) {
	outputs := make(map[string]capability.Output, len(p.Capabilities))
	for _, id := range p.Capabilities {
		output, known := capability.Lookup(id)
		if _, duplicate := outputs[id]; !known || duplicate {
			return registered{}, fmt.Errorf("plugin %q: unknown or duplicate capability %q", p.ID, id)
		}
		outputs[id] = output
	}
	return registered{Plugin: *p, outputs: outputs}, nil
}

// Enabled lets the caller skip even the policy queries for an empty registry.
func (e *Engine) Enabled() bool { return e != nil && len(e.plugins) > 0 }

// Run accepts only hosts admitted by scan policy. Prefixes include known
// network boundaries for routed destinations. Changed IDs are returned in
// scan order, even if collection was canceled after some successful writes.
func (e *Engine) Run(ctx context.Context, hosts []Host, prefixes []netip.Prefix) []uuid.UUID {
	if !e.Enabled() {
		return nil
	}
	changed := make([]bool, len(hosts))
	seen := make(map[uuid.UUID]bool, len(hosts))
	var wg sync.WaitGroup
	remaining := len(hosts)
schedule:
	for i := range hosts {
		h := &hosts[i]
		if ctx.Err() != nil {
			break
		}
		remaining--
		if h.ID == uuid.Nil || seen[h.ID] || h.PortState == nil || h.CanProbe == nil ||
			!unicastIPv4(h.Address, prefixes) {
			continue
		}
		jobs := e.jobs(ctx, h)
		if len(jobs) == 0 {
			continue
		}
		seen[h.ID] = true
		select {
		case e.slots <- struct{}{}:
		case <-ctx.Done():
			remaining++
			break schedule
		}
		wg.Go(func() {
			defer func() { <-e.slots }()
			changed[i] = e.runHost(ctx, h.ID, jobs)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		slog.WarnContext(ctx, "identification batch interrupted", "unscheduled", remaining, "error", err)
	}
	var ids []uuid.UUID
	for i, ok := range changed {
		if ok {
			ids = append(ids, hosts[i].ID)
		}
	}
	return ids
}

type job struct {
	*registered
	target    Target
	canProbe  Policy
	networkID uuid.UUID
	report    func(string)
}

// Resolve port evidence before waiting for a slot. An unrelated scan should
// never queue behind active probes or delay the post-scan hook.
func (e *Engine) jobs(ctx context.Context, h *Host) []job {
	defer func() {
		if recover() != nil {
			slog.WarnContext(ctx, "identification port lookup panicked", "host_id", h.ID)
		}
	}()
	var jobs []job
	for i := range e.plugins {
		p := &e.plugins[i]
		if h.OnlyPlugin != "" && h.OnlyPlugin != p.ID {
			continue
		}
		endpoint := p.Endpoint()
		state := h.PortState(endpoint)
		eligible := state == Open || (p.AllowOpenFiltered && state == OpenOrFiltered)
		if !eligible {
			continue
		}
		t := Target{Endpoint: netip.AddrPortFrom(h.Address, endpoint.Port), Protocol: endpoint.Protocol,
			MAC: h.MAC, State: state}
		t.ConfiguredNetworks = h.ConfiguredNetworks
		facts := h.Evidence
		facts.State = state
		if p.Matches(facts) {
			jobs = append(jobs, job{registered: p, target: t, canProbe: h.CanProbe,
				networkID: h.NetworkID, report: h.Report})
		}
	}
	return jobs
}

// Matches isolates trigger failures during both planning and collection.
func (p *Plugin) Matches(facts Evidence) bool {
	defer func() {
		if recover() != nil {
			slog.Warn("identification eligibility check panicked", "plugin", p.ID)
		}
	}()
	return p.Trigger(facts)
}

func (e *Engine) runHost(ctx context.Context, id uuid.UUID, jobs []job) bool {
	// Admission includes the first rate token. Queueing must not shorten
	// the host's budget for policy checks, exchanges and writes.
	if e.sends.Wait(ctx) != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, e.limits.HostTimeout)
	defer cancel()
	changed := false
	remaining := e.limits.AttemptsPerHost
	for i := range jobs {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		if i > 0 && e.sends.Wait(ctx) != nil {
			break
		}
		remaining--
		if e.attempt(ctx, id, &jobs[i]) {
			changed = true
		}
	}
	return changed
}

func (e *Engine) attempt(ctx context.Context, id uuid.UUID, j *job) bool {
	// A failing collector must not prevent later plugins from running. Never
	// log raw replies, plugin error text or panic values from network input.
	defer func() {
		if recover() != nil {
			slog.WarnContext(ctx, "identification plugin panicked", "plugin", j.ID, "host_id", id)
		}
	}()
	observation, ok := e.collect(ctx, id, j)
	if !ok || ctx.Err() != nil {
		return false
	}
	changed, err := e.writer.WriteObservation(ctx, observation)
	if err != nil {
		slog.WarnContext(ctx, "identification write failed", "plugin", j.ID, "host_id", id, "error", err)
		return false
	}
	return changed
}

type exchangeFunc func(context.Context, netip.AddrPort) ([]byte, error)

func (e *Engine) prepare(ctx context.Context, p *job) (exchangeFunc, time.Duration) {
	timeout := e.limits.ProbeTimeout
	t := p.target
	exchange := exchangeIPP
	if p.UDPPort != 0 {
		build, cancelBuild := context.WithTimeout(ctx, timeout)
		defer cancelBuild()
		request, err := p.Request(build, t)
		if err != nil || build.Err() != nil {
			return nil, 0
		}
		exchange = func(ctx context.Context, endpoint netip.AddrPort) ([]byte, error) {
			return exchangeUDP(ctx, endpoint, request)
		}
	} else if p.HTTP.Port != 0 {
		exchange = func(ctx context.Context, endpoint netip.AddrPort) ([]byte, error) {
			return exchangeHTTP(ctx, endpoint, p.HTTP)
		}
	} else if e.limits.IPPTimeout > 0 {
		timeout = e.limits.IPPTimeout
	}
	return exchange, timeout
}

func (e *Engine) collect(ctx context.Context, id uuid.UUID, p *job) (Observation, bool) {
	exchange, timeout := e.prepare(ctx, p)
	if exchange == nil {
		return Observation{}, false
	}
	t := p.target
	snapshot, err := p.canProbe(ctx, id, t.Endpoint.Addr().String(), t.MAC)
	if err != nil {
		slog.WarnContext(ctx, "identification policy unavailable", "host_id", id, "error", err)
		return Observation{}, false
	}
	if snapshot == "" {
		return Observation{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, err := exchange(ctx, t.Endpoint)
	p.reportExchange(err)
	if ctx.Err() != nil {
		return Observation{}, false
	}
	o := Observation{
		HostID: id, Target: t, Source: p.ID, ObservedAt: time.Now().UTC(),
		NetworkID: p.networkID, Snapshot: snapshot,
	}
	if err != nil {
		o.Declined = errors.Is(err, errHTTPUnusableReply)
		return o, o.Declined
	}
	values, err := p.Decode(ctx, t, reply)
	if ctx.Err() != nil {
		return Observation{}, false
	}
	if err != nil || len(values) == 0 {
		o.Declined = p.HTTP.Port != 0
		return o, o.Declined
	}
	for _, v := range values {
		output, ok := p.outputs[v.Capability]
		if !ok {
			return Observation{}, false
		}
		o.Facts = append(o.Facts, capability.StoredFact{
			Source: v.Capability, ParserRef: output.ParserRef, Value: v.Text, Interfaces: v.Interfaces,
		})
	}
	if !o.Valid() {
		return Observation{}, false
	}
	p.reportAnswer(values)
	return o, true
}

func (p *job) reportAnswer(values []Value) {
	if p.report == nil {
		return
	}
	outcome := "answered"
	if p.ReplySummary != nil {
		outcome += "|" + p.ReplySummary(values)
	}
	p.report(outcome)
}

func (p *job) reportExchange(err error) {
	if p.report == nil {
		return
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		p.report("no_reply")
		return
	}
	p.report("asked")
}

// Valid verifies a complete reply against the currently reviewed parsers.
// A zero port denotes a host assertion with no listener state.
func (o Observation) Valid() bool {
	if o.HostID == uuid.Nil || !pluginID.MatchString(o.Source) || o.ObservedAt.IsZero() ||
		!o.Target.Endpoint.Addr().Is4() {
		return false
	}
	if !o.Target.validState() {
		return false
	}
	if o.Declined {
		return o.Target.Protocol == tcpProtocol && len(o.Facts) == 0
	}
	return len(o.Facts) != 0 && o.validFacts()
}

func (t Target) validState() bool {
	if t.Endpoint.Port() == 0 {
		return t.State == Ineligible && t.Protocol == ""
	}
	return t.Protocol == tcpProtocol && t.State == Open ||
		t.Protocol == "udp" && (t.State == Open || t.State == OpenOrFiltered)
}

func (o Observation) validFacts() bool {
	remaining := maxDatagram
	for _, f := range o.Facts {
		c, ok := capability.Lookup(f.Source)
		if !ok || c.ParserRef != f.ParserRef || len(f.Value) > remaining ||
			!utf8.ValidString(f.Value) || strings.ContainsRune(f.Value, 0) || strings.TrimSpace(f.Value) == "" {
			return false
		}
		remaining -= len(f.Value)
	}
	return true
}
