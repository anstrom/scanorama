package products

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"
)

// ObservationRef records where and when evidence was collected. HostID is the
// inventory identity at collection time. Scope distinguishes address spaces
// such as separate sites using the same private subnet.
type ObservationRef struct {
	ID         uuid.UUID
	HostID     uuid.UUID
	ObservedAt time.Time
	Scope      string
	Address    netip.Addr
	// Leave these fields empty for a host observation. VirtualHost is the
	// requested HTTP host or TLS server name, when known.
	Transport   string
	Port        uint16
	VirtualHost string
	PortState   string
}

// HostContext describes one inventory report. A form such as virtual-machine
// can coexist with several roles. Different sources supply separate reports.
type HostContext struct {
	Source string
	Form   string
	Roles  []string
}

func (h HostContext) validate(port uint16) error {
	if h.Form == "" && len(h.Roles) == 0 && h.Source == "" {
		return nil
	}
	if port != 0 || h.Source == "" || (h.Form == "" && len(h.Roles) == 0) || slices.Contains(h.Roles, "") {
		return errors.New("host context requires a host observation, source and form or roles")
	}
	return nil
}

// Observation contains signals from exactly one host or endpoint observation.
// Never populate it with the host-wide aggregate of multiple probes.
type Observation struct {
	ObservationRef
	Context HostContext
	Signals Signals
}

// ObservedMatch retains the evidence location even for an unresolved result.
// Like Evaluation, this includes private values and is not an API response.
type ObservedMatch struct {
	ObservationRef
	Context   HostContext
	RulesHash string
	Evaluation
}

// Timeline evaluates each observation independently under this catalog.
// Equal times retain input order. No gaps, moves or closures are inferred.
func (c *Catalog) Timeline(observations []Observation) ([]ObservedMatch, error) {
	results := make([]ObservedMatch, 0, len(observations))
	seen := make(map[uuid.UUID]bool, len(observations))
	for i := range observations {
		o := &observations[i]
		if seen[o.ID] {
			return nil, fmt.Errorf("observation %d: duplicate ID", i)
		}
		seen[o.ID] = true
		signals, err := o.scopedSignals()
		if err != nil {
			return nil, fmt.Errorf("observation %d: %w", i, err)
		}
		if err := o.Context.validate(o.Port); err != nil {
			return nil, fmt.Errorf("observation %d: %w", i, err)
		}
		context := o.Context
		context.Roles = slices.Clone(context.Roles)
		results = append(results, ObservedMatch{
			Context:        context,
			ObservationRef: o.ObservationRef, RulesHash: c.RulesHash(), Evaluation: c.Evaluate(signals),
		})
	}
	slices.SortStableFunc(results, func(a, b ObservedMatch) int {
		return a.ObservedAt.Compare(b.ObservedAt)
	})
	return results, nil
}

func (r ObservationRef) validLocation() bool {
	return r.ID != uuid.Nil && r.HostID != uuid.Nil && !r.ObservedAt.IsZero() && r.Scope != "" && r.Address.IsValid()
}

func (o *Observation) scopedSignals() (Signals, error) {
	if !o.validLocation() {
		return nil, errors.New("missing observation identity, time or location")
	}
	if _, ok := o.Signals["port"]; ok {
		return nil, errors.New("port evidence comes from the endpoint")
	}
	if o.Port == 0 {
		if o.Transport != "" || o.VirtualHost != "" || o.PortState != "" {
			return nil, errors.New("endpoint fields require a port")
		}
		return o.Signals, nil
	}
	if o.Transport != "tcp" && o.Transport != "udp" {
		return nil, errors.New("expected tcp or udp")
	}
	switch o.PortState {
	case "open":
		signals := make(Signals, len(o.Signals)+1)
		for key, values := range o.Signals {
			signals[key] = values
		}
		signals["port"] = []string{fmt.Sprintf("%d/%s", o.Port, o.Transport)}
		return signals, nil
	case "closed", "filtered", "unknown":
		if len(o.Signals) != 0 {
			return nil, errors.New("only an open endpoint can supply service evidence")
		}
		return nil, nil
	default:
		return nil, errors.New("missing or invalid port state")
	}
}
