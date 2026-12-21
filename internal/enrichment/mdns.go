package enrichment

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	mdnsDefaultTimeout = 2 * time.Second
	mdnsDefaultPort    = 5353
	mdnsConcurrency    = 10
)

// MDNSNameWriter persists resolved mDNS .local names for hosts.
// *db.DeviceRepository satisfies this interface.
type MDNSNameWriter interface {
	UpdateMDNSName(ctx context.Context, hostID uuid.UUID, name string) error
}

// MDNSEnricher queries a host directly (unicast) on its mDNS port using a
// DNS PTR query for the reversed-IP .in-addr.arpa name. Apple, Android, and
// Linux/avahi devices respond with a stable .local name.
//
// This is not multicast mDNS browsing — it is a targeted unicast query sent
// directly to the host IP. No listener is required.
type MDNSEnricher struct {
	timeout time.Duration
	port    int
	logger  *slog.Logger
}

// MDNSOption configures an MDNSEnricher.
type MDNSOption func(*MDNSEnricher)

// WithMDNSTimeout overrides the per-query deadline (default: 2s).
func WithMDNSTimeout(d time.Duration) MDNSOption {
	return func(e *MDNSEnricher) { e.timeout = d }
}

// WithMDNSPort overrides the destination port (default: 5353). Intended for
// testing only — production always uses port 5353.
func WithMDNSPort(p int) MDNSOption {
	return func(e *MDNSEnricher) { e.port = p }
}

// NewMDNSEnricher creates an MDNSEnricher with the given options.
func NewMDNSEnricher(opts ...MDNSOption) *MDNSEnricher {
	e := &MDNSEnricher{
		timeout: mdnsDefaultTimeout,
		port:    mdnsDefaultPort,
		logger:  slog.Default(),
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Enrich sends a unicast DNS PTR query to <ip>:<port> and returns the resolved
// .local name, stripped of its trailing dot. Returns ("", nil) when the host
// does not respond, returns NXDOMAIN, or has no PTR record — a non-response is
// not treated as an error.
func (e *MDNSEnricher) Enrich(ctx context.Context, ip string) (string, error) {
	arpa, err := dns.ReverseAddr(ip)
	if err != nil {
		return "", fmt.Errorf("mdns: build reverse addr for %s: %w", ip, err)
	}

	msg := new(dns.Msg)
	msg.SetQuestion(arpa, dns.TypePTR)
	msg.RecursionDesired = false

	timeout := e.timeout
	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}

	client := &dns.Client{
		Net:     "udp",
		Timeout: timeout,
	}

	target := net.JoinHostPort(ip, fmt.Sprintf("%d", e.port))
	resp, _, err := client.ExchangeContext(ctx, msg, target)
	if err != nil {
		// Timeout or connection refused — the host simply does not support mDNS.
		e.logger.Debug("mdns: no response", "ip", ip, "error", err)
		return "", nil
	}
	if resp == nil || len(resp.Answer) == 0 {
		return "", nil
	}

	for _, rr := range resp.Answer {
		ptr, ok := rr.(*dns.PTR)
		if !ok {
			continue
		}
		if !strings.EqualFold(ptr.Hdr.Name, arpa) {
			continue
		}
		name := strings.TrimSpace(strings.TrimSuffix(ptr.Ptr, "."))
		if !strings.HasSuffix(strings.ToLower(name), ".local") {
			continue
		}
		e.logger.Debug("mdns: resolved", "ip", ip, "name", name)
		return name, nil
	}
	return "", nil
}

// EnrichHosts queries each host for its mDNS PTR name with bounded concurrency
// and persists non-empty names via writer. It returns the IDs of hosts whose
// mDNS name was successfully persisted so callers can refresh dependent fields
// such as device type. Errors are logged rather than returned: enrichment is
// best-effort.
func (e *MDNSEnricher) EnrichHosts(
	ctx context.Context, hosts []*db.Host, writer MDNSNameWriter,
) []uuid.UUID {
	if len(hosts) == 0 || writer == nil {
		return nil
	}

	sem := make(chan struct{}, mdnsConcurrency)
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		updated []uuid.UUID
	)

	for _, h := range hosts {
		if h == nil || len(h.IPAddress.IP) == 0 {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return updated
		}

		wg.Add(1)
		go func(host *db.Host) {
			defer wg.Done()
			defer func() { <-sem }()

			name, err := e.Enrich(ctx, host.IPAddress.String())
			if err != nil {
				e.logger.Debug("mdns: enrichment failed",
					"host_id", host.ID, "ip", host.IPAddress.String(), "error", err)
				return
			}
			name = strings.TrimSpace(name)
			if name == "" {
				return
			}
			if err := writer.UpdateMDNSName(ctx, host.ID, name); err != nil {
				e.logger.Warn("mdns: failed to persist resolved name",
					"host_id", host.ID, "name", name, "error", err)
				return
			}
			mu.Lock()
			updated = append(updated, host.ID)
			mu.Unlock()
		}(h)
	}

	wg.Wait()
	return updated
}
