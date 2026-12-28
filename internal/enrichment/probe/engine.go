// Package probe runs reviewed identification plugins against endpoints already
// observed by a local scan. Plugins build requests and decode replies. Only
// the runner selects destinations, performs I/O and attributes observations.
package probe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/products"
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
// It is called immediately before each exchange and fails closed on error.
type Policy func(ctx context.Context, id uuid.UUID, address, mac string) (bool, error)

// Host is constructed from a successfully stored local scan result. UDPState
// reads the actual report, including summarized ranges, without expanding it.
type Host struct {
	ID       uuid.UUID
	Address  netip.Addr
	MAC      string
	UDPState func(uint16) State
	CanProbe Policy
}

// Target contains no handles to mutable inventory or network configuration.
type Target struct {
	Endpoint netip.AddrPort
	MAC      string
	State    State
}

// Value names one reviewed capability. The engine supplies parser provenance.
type Value struct {
	Capability string
	Text       string
}

// Plugin declares one bounded UDP request/reply exchange. Callbacks are trusted
// Go code, must be concurrency safe, and must not do their own I/O. Eligible
// may be nil and must be a quick predicate. Request and Decode must honor
// cancellation. A decoder returns no values when the reply does not match.
type Plugin struct {
	ID                string
	UDPPort           uint16
	AllowOpenFiltered bool
	Capabilities      []string
	Eligible          func(Target) bool
	Request           func(context.Context, Target) ([]byte, error)
	Decode            func(context.Context, Target, []byte) ([]Value, error)
}

// Observation is exactly one reply. ObservedAt is the receive time, never
// the time at which a potentially slow writer completed.
type Observation struct {
	HostID     uuid.UUID
	Target     Target
	Source     string
	ObservedAt time.Time
	Facts      []products.StoredFact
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
}

type registered struct {
	Plugin
	outputs map[string]products.Capability
}

// Engine is immutable after registration. Share it across scans for the same
// inventory to bound the total number of active hosts.
type Engine struct {
	plugins []registered
	writer  Writer
	limits  Limits
	slots   chan struct{}
}

var pluginID = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+)*$`)

// New validates the full registry before enabling any plugin. Declaration
// order determines which plugins have priority within the host budget.
func New(limits Limits, writer Writer, plugins ...Plugin) (*Engine, error) {
	if limits.Concurrency <= 0 || limits.AttemptsPerHost <= 0 || limits.HostTimeout <= 0 || limits.ProbeTimeout <= 0 {
		return nil, errors.New("probe limits must be positive")
	}
	if writer == nil {
		return nil, errors.New("missing observation writer")
	}
	e := &Engine{writer: writer, limits: limits, slots: make(chan struct{}, limits.Concurrency)}
	seen := make(map[string]bool, len(plugins))
	for _, p := range plugins {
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

func register(p Plugin) (registered, error) {
	if !pluginID.MatchString(p.ID) || p.UDPPort == 0 ||
		p.Request == nil || p.Decode == nil || len(p.Capabilities) == 0 {
		return registered{}, fmt.Errorf("invalid probe plugin %q", p.ID)
	}
	outputs := make(map[string]products.Capability, len(p.Capabilities))
	for _, id := range p.Capabilities {
		capability, known := products.LookupCapability(id)
		if _, duplicate := outputs[id]; !known || duplicate {
			return registered{}, fmt.Errorf("plugin %q: unknown or duplicate capability %q", p.ID, id)
		}
		outputs[id] = capability
	}
	return registered{Plugin: p, outputs: outputs}, nil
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
	for i, h := range hosts {
		if ctx.Err() != nil {
			break
		}
		remaining--
		if h.ID == uuid.Nil || seen[h.ID] || h.UDPState == nil || h.CanProbe == nil ||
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
	target   Target
	canProbe Policy
}

// Resolve port evidence before waiting for a slot. A TCP-only scan should
// never queue behind active probes or delay the post-scan hook.
func (e *Engine) jobs(ctx context.Context, h Host) []job {
	defer func() {
		if recover() != nil {
			slog.WarnContext(ctx, "identification port lookup panicked", "host_id", h.ID)
		}
	}()
	var jobs []job
	for i := range e.plugins {
		p := &e.plugins[i]
		state := h.UDPState(p.UDPPort)
		eligible := state == Open || (p.AllowOpenFiltered && state == OpenOrFiltered)
		if !eligible {
			continue
		}
		t := Target{Endpoint: netip.AddrPortFrom(h.Address, p.UDPPort), MAC: h.MAC, State: state}
		if p.accepts(ctx, t) {
			jobs = append(jobs, job{p, t, h.CanProbe})
		}
	}
	return jobs
}

func (p *registered) accepts(ctx context.Context, t Target) bool {
	defer func() {
		if recover() != nil {
			slog.WarnContext(ctx, "identification eligibility check panicked", "plugin", p.ID)
		}
	}()
	return p.Eligible == nil || p.Eligible(t)
}

func (e *Engine) runHost(ctx context.Context, id uuid.UUID, jobs []job) bool {
	ctx, cancel := context.WithTimeout(ctx, e.limits.HostTimeout)
	defer cancel()
	changed := false
	remaining := e.limits.AttemptsPerHost
	for _, j := range jobs {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		remaining--
		if e.attempt(ctx, id, j) {
			changed = true
		}
	}
	return changed
}

func (e *Engine) attempt(ctx context.Context, id uuid.UUID, j job) bool {
	// A failing collector must not prevent later plugins from running. Never
	// log raw replies, plugin error text or panic values from network input.
	defer func() {
		if recover() != nil {
			slog.WarnContext(ctx, "identification plugin panicked", "plugin", j.ID, "host_id", id)
		}
	}()
	observation, ok := j.collect(ctx, id, e.limits.ProbeTimeout)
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

func (p job) collect(ctx context.Context, id uuid.UUID, timeout time.Duration) (Observation, bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := p.target
	request, err := p.Request(ctx, t)
	if err != nil || ctx.Err() != nil {
		return Observation{}, false
	}
	allowed, err := p.canProbe(ctx, id, t.Endpoint.Addr().String(), t.MAC)
	if err != nil {
		slog.WarnContext(ctx, "identification policy unavailable", "host_id", id, "error", err)
		return Observation{}, false
	}
	if !allowed {
		return Observation{}, false
	}
	reply, err := exchangeUDP(ctx, t.Endpoint, request)
	if err != nil {
		return Observation{}, false
	}
	received := time.Now().UTC()
	values, err := p.Decode(ctx, t, reply)
	if err != nil || len(values) == 0 || ctx.Err() != nil {
		return Observation{}, false
	}
	o := Observation{HostID: id, Target: t, Source: p.ID, ObservedAt: received}
	remaining := maxDatagram
	for _, v := range values {
		capability, ok := p.outputs[v.Capability]
		if !ok || len(v.Text) > remaining || !utf8.ValidString(v.Text) || strings.ContainsRune(v.Text, 0) ||
			strings.TrimSpace(v.Text) == "" {
			return Observation{}, false
		}
		remaining -= len(v.Text)
		o.Facts = append(o.Facts, products.StoredFact{
			Source: v.Capability, ParserRef: capability.ParserRef, Value: v.Text,
		})
	}
	return o, true
}
