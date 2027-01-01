package enrichment

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"

	"github.com/anstrom/scanorama/internal/capability"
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
	runCheck(ctx, CheckMDNS, 0, checkAsked, "")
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

	runNameCheck(ctx, CheckMDNS, info.Name)
	if info.Name != "" {
		owner := mdnsOwner{fqdn: dns.Fqdn(info.Name), ip: net.ParseIP(ip)}
		owner.readModel(e.serviceRecords(ctx, target, owner, records), &info)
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
	var timeout net.Error
	if qtype == dns.TypePTR && !dns.IsSubDomain("local.", name) &&
		errors.As(err, &timeout) && timeout.Timeout() && ctx.Err() != context.Canceled {
		runCheck(ctx, CheckMDNS, 0, checkNoReply, "")
	}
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

type mdnsOwner struct {
	fqdn string
	ip   net.IP
}

func (e *MDNSEnricher) serviceRecords(ctx context.Context, target string, host mdnsOwner, reverse []dns.RR) []dns.RR {
	ctx, cancel := context.WithTimeout(ctx, e.serviceTimeout)
	defer cancel()

	fqdn := host.fqdn
	label := fqdn[:len(fqdn)-len("local.")]
	records := reverseTXT(reverse, label, fqdn)
	records = appendOwnership(records, reverse)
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
		host.readModel(matchingTXT(records, label+deviceInfoService), &info)
		select {
		case <-directDone:
			host.readModel(direct, &info)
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

// Prefer a matching SRV. A single unambiguous PTR can still give a model.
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

func appendOwnership(dst, records []dns.RR) []dns.RR {
	for _, rr := range records {
		switch rr.(type) {
		case *dns.SRV, *dns.A, *dns.AAAA:
			dst = append(dst, rr)
		}
	}
	return dst
}

// Keep ownership records from both replies. A contradictory follow-up
// invalidates even an SRV match from the first reply.
func (e *MDNSEnricher) instanceTXT(ctx context.Context, target, owner string, extra []dns.RR) []dns.RR {
	if owner == "" {
		return nil
	}
	records := matchingTXT(extra, owner)
	if len(records) == 0 {
		follow := e.query(ctx, target, owner, dns.TypeTXT)
		records = appendOwnership(matchingTXT(follow, owner), follow)
	}
	records = appendOwnership(records, extra)
	// Spend the remaining service budget on an SRV when it can show that a
	// sleep proxy answered for another device. Silence keeps the model.
	service := airPlayService
	if isInstance(owner, raopService) {
		service = raopService
	}
	if !isInstance(owner, service) || srvTarget(records, owner) != "" {
		return records
	}
	for _, rr := range records {
		if txt, ok := rr.(*dns.TXT); ok && serviceModel(txt.Txt, service) != "" {
			return appendOwnership(records, e.query(ctx, target, owner, dns.TypeSRV))
		}
	}
	return records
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

// A multihomed host can supply several addresses. Only a nonempty set
// for the queried family that excludes our address contradicts the PTR.
func (host mdnsOwner) addressesAgree(records []dns.RR) bool {
	ipv4 := host.ip.To4() != nil
	found := false
	for _, rr := range records {
		if !strings.EqualFold(rr.Header().Name, host.fqdn) {
			continue
		}
		switch r := rr.(type) {
		case *dns.A:
			if ipv4 && host.ip.Equal(r.A) {
				return true
			}
			found = found || ipv4
		case *dns.AAAA:
			if !ipv4 && host.ip.Equal(r.AAAA) {
				return true
			}
			found = found || !ipv4
		}
	}
	return !found
}

// Missing SRV data leaves a model usable. A different target invalidates
// it. A friendly device-info label can borrow the matching AirPlay SRV.
func (host mdnsOwner) servicePort(records []dns.RR, name, service string) (port uint16, consistent bool) {
	var companion string
	if service == deviceInfoService {
		companion = name[:len(name)-len(service)] + airPlayService
	}
	var ambiguous bool
	for _, rr := range records {
		r, ok := rr.(*dns.SRV)
		if !ok || !strings.EqualFold(r.Hdr.Name, name) && !strings.EqualFold(r.Hdr.Name, companion) {
			continue
		}
		if !strings.EqualFold(r.Target, host.fqdn) {
			return 0, false
		}
		ambiguous = ambiguous || port != 0 && port != r.Port
		port = r.Port
	}
	if ambiguous {
		return 0, true
	}
	return port, true
}

// Keep every distinct model in a browse. Only the resolver knows whether
// two different codes or model names identify the same catalog product.
func (host mdnsOwner) readModel(records []dns.RR, info *db.MDNSInfo) {
	if !host.addressesAgree(records) {
		return
	}
	var claims []string
	for _, service := range []string{deviceInfoService, airPlayService, raopService} {
		for _, rr := range records {
			txt, ok := rr.(*dns.TXT)
			if !ok || !isInstance(txt.Hdr.Name, service) {
				continue
			}
			port, consistent := host.servicePort(records, txt.Hdr.Name, service)
			if model := serviceModel(txt.Txt, service); consistent && model != "" {
				host.readAdvertisement(info, service, port, txt)
				if !slices.ContainsFunc(claims, func(seen string) bool {
					return devicetype.SameMDNSHardware(seen, model)
				}) {
					claims = append(claims, model)
				}
			}
		}
	}
	switch len(claims) {
	case 0:
	case 1:
		info.Model, info.Conflict = claims[0], nil
	default:
		info.Model, info.Conflict = "", claims
		info.OSVersion, info.OSXVersion = "", ""
		info.ServicePort = 0
	}
}

// Keep the service port of the release we use. A public AirPlay release
// is more precise than a device-info generation.
func (host mdnsOwner) readAdvertisement(info *db.MDNSInfo, service string, port uint16, txt *dns.TXT) {
	if info.OSXVersion == "" {
		info.ServicePort = cmp.Or(info.ServicePort, port)
	}
	switch {
	case service == deviceInfoService:
		label := txt.Hdr.Name[:len(txt.Hdr.Name)-len(service)]
		if port != 0 || strings.EqualFold(label+"local.", host.fqdn) {
			info.OSXVersion = cmp.Or(info.OSXVersion, capability.MDNSTXTVersion("_device-info._tcp", txt.Txt))
		}
	case service == airPlayService && port != 0:
		if version := capability.MDNSTXTVersion("_airplay._tcp", txt.Txt); version != "" && info.OSVersion == "" {
			info.OSVersion, info.ServicePort = version, port
		}
	}
}

func serviceModel(fields []string, service string) string {
	var model string
	if service == raopService {
		model = txtValue(fields, "am")
	}
	return cmp.Or(model, txtValue(fields, "model"))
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
			if info.Empty() {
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
