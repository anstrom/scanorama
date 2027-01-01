package evidencerules

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
)

const (
	transportTCP = "tcp"
	transportUDP = "udp"
	maxPort      = 1<<16 - 1

	maxValueBytes        = 4 << 10
	maxObservationValues = 256
)

// Observation is what one source reported about the host or about one endpoint
// at one time. Never merge the values of several ports or hosts into one: the
// endpoint of a match comes from its observation.
//
// A value read from a port does not say that the port is open now. Only an
// observation that found it open states SignalPort, as PortSignal gives it.
//
// The caller decides which stored evidence may still identify a host. An
// observation passed to Evaluate counts.
type Observation struct {
	ID         string           `json:"id"`
	Subject    identity.Subject `json:"subject"`
	ObservedAt time.Time        `json:"observed_at"`
	Source     string           `json:"source"`
	Signals    Signals          `json:"signals"`
	// RawBanner is what the listener sent, when the service_banner value has a
	// service name or version in front of it. Shared evidence matches both.
	RawBanner string `json:"raw_banner,omitempty"`
	// Cut names the signals whose value may be only the start of the observed
	// one. An exact rule does not match it.
	Cut []Signal `json:"cut,omitempty"`
	// PrivateAdapter marks a locally administered address. It cannot attest
	// to an adapter maker for a model table.
	PrivateAdapter bool `json:"-"`
}

func (o *Observation) validate() error {
	s := o.Subject.Key()
	if o.ID == "" || s.HostID == "" || s.Scope == "" || o.Source == "" || o.ObservedAt.IsZero() {
		return errors.New("an observation requires an ID, a source, a scope, a host and a time")
	}
	if err := o.validateEndpoint(); err != nil {
		return err
	}
	if len(o.RawBanner) > maxValueBytes {
		return fmt.Errorf("a raw banner can have at most %d bytes", maxValueBytes)
	}
	count := 0
	for signal, values := range o.Signals {
		policy, known := signalPolicies[signal]
		if !known {
			return fmt.Errorf("signal %q cannot be observed", signal)
		}
		if policy.endpoint != (s.Port != 0) {
			return fmt.Errorf("signal %q does not belong to this kind of observation", signal)
		}
		if signal == SignalPort && !slices.Equal(values, []string{PortSignal(s.Port, s.Transport)}) {
			return errors.New("the port signal must be the port of the endpoint")
		}
		count += len(values)
		long := slices.ContainsFunc(values, func(v string) bool { return len(v) > maxValueBytes })
		if long || count > maxObservationValues {
			return fmt.Errorf("an observation can have at most %d values of %d bytes",
				maxObservationValues, maxValueBytes)
		}
	}
	return nil
}

// PortSignal is the value of SignalPort for a port, such as 9100/tcp.
func PortSignal(port int, transport string) string { return fmt.Sprintf("%d/%s", port, transport) }

// validateEndpoint accepts a host without a port, or a complete endpoint.
func (o *Observation) validateEndpoint() error {
	if s := &o.Subject; s.Port == 0 {
		if s.Transport != "" || s.VirtualHost != "" {
			return errors.New("endpoint fields require a port")
		}
		return nil
	}
	s := o.Subject.Key()
	_, err := netip.ParseAddr(s.Address)
	if err != nil || s.Port < 0 || s.Port > maxPort || s.Transport != transportTCP && s.Transport != transportUDP {
		return errors.New("an endpoint requires a valid address, tcp or udp, and a port from 1 to 65535")
	}
	return nil
}

// validateObservations estimates the buffer size for matching. Most signals
// have one value, but a certificate, for example, can have several.
func validateObservations(ctx context.Context, observations []Observation) (int, error) {
	size := 0
	seen := make(map[string]bool, len(observations))
	for i := range observations {
		o := &observations[i]
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := o.validate(); err != nil {
			return 0, fmt.Errorf("observation %d: %w", i, err)
		}
		if seen[o.ID] {
			return 0, fmt.Errorf("observation %d: repeated ID", i)
		}
		seen[o.ID] = true
		size += len(o.Signals)
		if o.Subject.HostID != observations[0].Subject.HostID || o.Subject.Scope != observations[0].Subject.Scope {
			return 0, fmt.Errorf("observation %d: belongs to another host", i)
		}
	}
	return size, nil
}
