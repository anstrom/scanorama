package enrichment

import (
	"cmp"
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
	mdnsServiceBudget  = 750 * time.Millisecond

	deviceInfoService = "_device-info._tcp.local."
	airPlayService    = "_airplay._tcp.local."
	raopService       = "_raop._tcp.local."
)

// MDNSWriter persists mDNS names and DNS-SD metadata for hosts.
// *db.DeviceRepository satisfies this interface.
type MDNSWriter interface {
	UpdateMDNSInfo(ctx context.Context, hostID uuid.UUID, info db.MDNSInfo) error
}

// MDNSEnricher queries a host directly (unicast) on its mDNS port using a
// DNS PTR query for the reversed-IP .in-addr.arpa name. Apple, Android, and
// Linux/avahi devices respond with a stable .local name.
//
// This is not multicast mDNS browsing — it is a targeted unicast query sent
// directly to the host IP. No listener is required.
type MDNSEnricher struct {
	timeout        time.Duration
	serviceTimeout time.Duration
	port           int
	logger         *slog.Logger
}

// MDNSOption configures an MDNSEnricher.
type MDNSOption func(*MDNSEnricher)

// WithMDNSTimeout overrides the per-host deadline (default: 2s).
func WithMDNSTimeout(d time.Duration) MDNSOption {
	return func(e *MDNSEnricher) { e.timeout = d }
}

// WithMDNSServiceTimeout limits all DNS-SD follow-ups together (default 750ms).
// The per-host deadline still applies.
func WithMDNSServiceTimeout(d time.Duration) MDNSOption {
	return func(e *MDNSEnricher) { e.serviceTimeout = d }
}

// WithMDNSPort overrides the destination port (default: 5353). Intended for
// testing only — production always uses port 5353.
func WithMDNSPort(p int) MDNSOption {
	return func(e *MDNSEnricher) { e.port = p }
}

// NewMDNSEnricher creates an MDNSEnricher with the given options.
func NewMDNSEnricher(opts ...MDNSOption) *MDNSEnricher {
	e := &MDNSEnricher{
		timeout:        mdnsDefaultTimeout,
		serviceTimeout: mdnsServiceBudget,
		port:           mdnsDefaultPort,
		logger:         slog.Default(),
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Enrich only follows up on hosts that answered the reverse PTR query.
// Silent hosts cost one lookup. All DNS-SD requests share a short budget
// within the host deadline, even when a service needs a second exchange.
func (e *MDNSEnricher) Enrich(ctx context.Context, ip string) (db.MDNSInfo, error) {
	arpa, err := dns.ReverseAddr(ip)
	if err != nil {
		return db.MDNSInfo{}, fmt.Errorf("mdns: build reverse addr for %s: %w", ip, err)
	}

	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	target := net.JoinHostPort(ip, fmt.Sprintf("%d", e.port))
	records := e.query(ctx, target, arpa, dns.TypePTR)
	var info db.MDNSInfo
	for _, rr := range records {
		ptr, ok := rr.(*dns.PTR)
		if !ok || !strings.EqualFold(ptr.Hdr.Name, arpa) {
			continue
		}
		name := strings.TrimSpace(strings.TrimSuffix(ptr.Ptr, "."))
		if strings.HasSuffix(strings.ToLower(name), ".local") {
			info.Name = name
			break
		}
	}

	// Some responders include service TXT records with the reverse answer.
	if info.Name != "" {
		records = append(records, e.serviceRecords(ctx, target, info.Name)...)
	}
	readModel(records, &info)
	return info, nil
}

// query treats missing or negative replies as a normal absence of data.
func (e *MDNSEnricher) query(ctx context.Context, target, name string, qtype uint16) []dns.RR {
	msg := new(dns.Msg)
	msg.SetQuestion(name, qtype)
	msg.RecursionDesired = false
	if dns.IsSubDomain("local.", name) {
		msg.SetEdns0(dns.DefaultMsgSize, false)
	}
	client := &dns.Client{Net: "udp", Timeout: e.timeout, UDPSize: dns.DefaultMsgSize}
	resp, _, err := client.ExchangeContext(ctx, msg, target)
	if err != nil || resp.Rcode != dns.RcodeSuccess {
		return nil
	}
	return append(resp.Answer, resp.Extra...)
}

func (e *MDNSEnricher) serviceRecords(ctx context.Context, target, name string) []dns.RR {
	ctx, cancel := context.WithTimeout(ctx, e.serviceTimeout)
	defer cancel()

	// Device-info often exists only under the host label. AirPlay and RAOP
	// instance names can differ from the host name, so ask for their PTRs.
	label := name[:len(name)-len(".local")]
	var direct, airplay, raop []dns.RR
	var wg sync.WaitGroup
	wg.Go(func() { airplay = e.browseService(ctx, target, airPlayService) })
	wg.Go(func() { raop = e.browseService(ctx, target, raopService) })
	direct = e.query(ctx, target, label+"."+deviceInfoService, dns.TypeTXT)
	wg.Wait()
	return append(append(direct, airplay...), raop...)
}

// browseService follows at most one instance, and only when the PTR response
// didn't already include its TXT record.
func (e *MDNSEnricher) browseService(ctx context.Context, target, service string) []dns.RR {
	records := e.query(ctx, target, service, dns.TypePTR)
	for _, rr := range records {
		ptr, ok := rr.(*dns.PTR)
		if !ok || !strings.EqualFold(ptr.Hdr.Name, service) || !isInstance(ptr.Ptr, service) {
			continue
		}
		for _, extra := range records {
			if txt, ok := extra.(*dns.TXT); ok && strings.EqualFold(txt.Hdr.Name, ptr.Ptr) {
				return records
			}
		}
		return append(records, e.query(ctx, target, ptr.Ptr, dns.TypeTXT)...)
	}
	return records
}

func isInstance(name, service string) bool {
	return dns.CountLabel(name) == dns.CountLabel(service)+1 && dns.IsSubDomain(service, name)
}

// readModel uses service priority, independent of packet or arrival order.
// A device can supply osxvers separately from its model.
func readModel(records []dns.RR, info *db.MDNSInfo) {
	for _, service := range []string{deviceInfoService, airPlayService, raopService} {
		for _, rr := range records {
			txt, ok := rr.(*dns.TXT)
			if ok && isInstance(txt.Hdr.Name, service) {
				readTXT(txt.Txt, service, info)
			}
		}
	}
}

func readTXT(fields []string, service string, info *db.MDNSInfo) {
	if info.Model == "" {
		if service == raopService {
			info.Model = txtValue(fields, "am")
		}
		info.Model = cmp.Or(info.Model, txtValue(fields, "model"))
	}
	if info.OSXVersion == "" {
		info.OSXVersion = txtValue(fields, "osxvers")
	}
}

func txtValue(fields []string, want string) string {
	for _, field := range fields {
		key, value, ok := strings.Cut(field, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), want) && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// EnrichHosts returns the IDs whose names or DNS-SD metadata were saved
// so the caller can immediately refresh device types. Errors are best-effort.
func (e *MDNSEnricher) EnrichHosts(
	ctx context.Context, hosts []*db.Host, writer MDNSWriter,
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

			info, err := e.Enrich(ctx, host.IPAddress.String())
			if err != nil {
				e.logger.Debug("mdns: enrichment failed",
					"host_id", host.ID, "ip", host.IPAddress.String(), "error", err)
				return
			}
			if info == (db.MDNSInfo{}) {
				return
			}
			if err := writer.UpdateMDNSInfo(ctx, host.ID, info); err != nil {
				e.logger.Warn("mdns: failed to persist host info",
					"host_id", host.ID, "name", info.Name, "error", err)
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
