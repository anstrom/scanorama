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
	"github.com/anstrom/scanorama/internal/devicetype"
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
// *db.HostRepository satisfies this interface.
type MDNSWriter interface {
	// MDNSSnapshot pins address ownership before starting a batch of lookups.
	MDNSSnapshot(context.Context) (string, error)

	// UpdateMDNSInfo saves what ip answered for the host. It returns false, and
	// writes nothing, when the host has left ip or a MAC conflict holds it.
	UpdateMDNSInfo(ctx context.Context, hostID uuid.UUID, ip db.IPAddr, info db.MDNSInfo) (bool, error)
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

	// lookup queries one address for EnrichHosts. It is Enrich unless a test
	// replaces it.
	lookup func(ctx context.Context, ip string) (db.MDNSInfo, error)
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
	e.lookup = e.Enrich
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

	if info.Name != "" {
		readModel(e.serviceRecords(ctx, target, info.Name, records), &info)
	}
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

// A sleep proxy may include records for other hosts in the reverse reply.
// Only trust a host label or an instance explicitly tied to this host by SRV.
func reverseTXT(records []dns.RR, label, fqdn string) []dns.RR {
	var result []dns.RR
	for _, rr := range records {
		txt, ok := rr.(*dns.TXT)
		if !ok {
			continue
		}
		name := txt.Hdr.Name
		target := srvTarget(records, name)
		if strings.EqualFold(target, fqdn) {
			result = append(result, txt)
		} else if target == "" && (strings.EqualFold(name, label+deviceInfoService) ||
			strings.EqualFold(name, label+airPlayService) || strings.EqualFold(name, label+raopService)) {
			result = append(result, txt)
		}
	}
	return result
}

func (e *MDNSEnricher) serviceRecords(ctx context.Context, target, name string, reverse []dns.RR) []dns.RR {
	ctx, cancel := context.WithTimeout(ctx, e.serviceTimeout)
	defer cancel()

	fqdn := dns.Fqdn(name)
	label := name[:len(name)-len(".local")] + "."
	records := reverseTXT(reverse, label, fqdn)
	var direct, airplay, raop []dns.RR
	var wg sync.WaitGroup
	wg.Go(func() {
		instance, extra := e.browseService(ctx, target, raopService, fqdn)
		raop = e.instanceTXT(ctx, target, instance, extra)
	})

	// A silent host-label lookup must not consume the friendly-name budget.
	// Keep listening for a late direct response even after starting fallback.
	directDone := make(chan struct{})
	deadline, _ := ctx.Deadline()
	halfway := time.After(time.Until(deadline) / 2)
	wg.Go(func() {
		defer close(directDone)
		direct = e.instanceTXT(ctx, target, label+deviceInfoService, nil)
	})
	instance, extra := e.browseService(ctx, target, airPlayService, fqdn)
	wg.Go(func() { airplay = e.instanceTXT(ctx, target, instance, extra) })

	var friendly []dns.RR
	if instance != "" && !strings.EqualFold(instance, label+airPlayService) {
		var info db.MDNSInfo
		readModel(matchingTXT(records, label+deviceInfoService), &info)
		select {
		case <-directDone:
			readModel(direct, &info)
		case <-halfway:
		}
		if info.Model == "" || info.OSXVersion == "" {
			owner := instance[:len(instance)-len(airPlayService)] + deviceInfoService
			friendly = e.instanceTXT(ctx, target, owner, extra)
		}
	}
	wg.Wait()
	records = append(records, direct...)
	records = append(records, friendly...)
	records = append(records, airplay...)
	return append(records, raop...)
}

// browseService prefers an SRV match regardless of PTR order. Without SRV,
// accept a single unambiguous PTR, never a known proxy target.
func (e *MDNSEnricher) browseService(ctx context.Context, target, service, fqdn string) (string, []dns.RR) {
	records := e.query(ctx, target, service, dns.TypePTR)
	var candidate string
	var ambiguous bool
	for _, rr := range records {
		ptr, ok := rr.(*dns.PTR)
		if !ok || !strings.EqualFold(ptr.Hdr.Name, service) || !isInstance(ptr.Ptr, service) {
			continue
		}
		host := srvTarget(records, ptr.Ptr)
		if strings.EqualFold(host, fqdn) {
			return ptr.Ptr, records
		}
		if host == "" {
			if candidate != "" && !strings.EqualFold(candidate, ptr.Ptr) {
				ambiguous = true
			}
			candidate = ptr.Ptr
		}
	}
	if ambiguous {
		return "", nil
	}
	return candidate, records
}

func srvTarget(records []dns.RR, name string) string {
	for _, rr := range records {
		if srv, ok := rr.(*dns.SRV); ok && strings.EqualFold(srv.Hdr.Name, name) {
			return srv.Target
		}
	}
	return ""
}

// Only return TXT records for the chosen owner, including on a follow-up.
func (e *MDNSEnricher) instanceTXT(ctx context.Context, target, owner string, extra []dns.RR) []dns.RR {
	if owner == "" {
		return nil
	}
	if records := matchingTXT(extra, owner); len(records) != 0 {
		return records
	}
	return matchingTXT(e.query(ctx, target, owner, dns.TypeTXT), owner)
}

func matchingTXT(records []dns.RR, owner string) []dns.RR {
	var result []dns.RR
	for _, rr := range records {
		if txt, ok := rr.(*dns.TXT); ok && strings.EqualFold(txt.Hdr.Name, owner) {
			result = append(result, txt)
		}
	}
	return result
}

func isInstance(name, service string) bool {
	return dns.CountLabel(name) == dns.CountLabel(service)+1 && dns.IsSubDomain(service, name)
}

// modelClaim is the model one service of the host reports.
type modelClaim struct {
	model    string
	hardware bool // a reviewed service and hardware identifier (devicetype.MDNSHardwareModel)
}

// readModel uses service priority, independent of packet or arrival order. A
// hardware identifier goes before a free-form model, and two different ones
// contradict each other, as they do for imported services (see db.MDNSInfo). A
// device can supply osxvers separately from its model.
func readModel(records []dns.RR, info *db.MDNSInfo) {
	var claims []modelClaim
	for _, service := range []string{deviceInfoService, airPlayService, raopService} {
		for _, rr := range records {
			txt, ok := rr.(*dns.TXT)
			if !ok || !isInstance(txt.Hdr.Name, service) {
				continue
			}
			if info.OSXVersion == "" {
				info.OSXVersion = txtValue(txt.Txt, "osxvers")
			}
			if model := serviceModel(txt.Txt, service); model != "" {
				claims = append(claims, modelClaim{model: model, hardware: isHardware(service, model)})
			}
		}
	}
	info.Model, info.Conflict = agreedModel(claims)
}

func serviceModel(fields []string, service string) string {
	var model string
	if service == raopService {
		model = txtValue(fields, "am")
	}
	return cmp.Or(model, txtValue(fields, "model"))
}

// isHardware reviews a device-info model like one of AirPlay: both name the
// machine that answers.
func isHardware(service, model string) bool {
	if service == deviceInfoService {
		service = airPlayService
	}
	return devicetype.MDNSHardwareModel(strings.TrimSuffix(service, ".local."), model)
}

// agreedModel returns the first hardware model, or else the first model. When
// two hardware models differ it returns those instead.
func agreedModel(claims []modelClaim) (model string, conflict [2]string) {
	hardware := false
	for _, claim := range claims {
		switch {
		case claim.hardware && hardware && !devicetype.SameMDNSHardware(claim.model, model):
			return "", [2]string{model, claim.model}
		case model == "" || (claim.hardware && !hardware):
			model, hardware = claim.model, claim.hardware
		}
	}
	return model, conflict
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
// An answer is dropped when its host lost the address since it was read.
func (e *MDNSEnricher) EnrichHosts(
	ctx context.Context, hosts []*db.Host, writer MDNSWriter,
) []uuid.UUID {
	if len(hosts) == 0 || writer == nil {
		return nil
	}

	snapshot, err := writer.MDNSSnapshot(ctx)
	if err != nil || snapshot == "" {
		e.logger.Warn("mdns: ownership unavailable", "error", err)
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

			started := time.Now()
			info, err := e.lookup(ctx, host.IPAddress.String())
			if err != nil {
				e.logger.Debug("mdns: enrichment failed",
					"host_id", host.ID, "ip", host.IPAddress.String(), "error", err)
				return
			}
			if info == (db.MDNSInfo{}) {
				return
			}
			info.Snapshot, info.ObservedAt = snapshot, started
			saved, err := writer.UpdateMDNSInfo(ctx, host.ID, host.IPAddress, info)
			if err != nil {
				e.logger.Warn("mdns: failed to persist host info",
					"host_id", host.ID, "name", info.Name, "error", err)
				return
			}
			if !saved {
				e.logger.Info("mdns: answer dropped, the host moved or has a pending MAC conflict",
					"host_id", host.ID, "ip", host.IPAddress.String())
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
