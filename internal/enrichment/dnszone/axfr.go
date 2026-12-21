package dnszone

import (
	"context"
	"encoding/base64"
	stderrors "errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	defaultDNSPort         = "53"
	defaultDialTimeout     = 10 * time.Second
	defaultReadTimeout     = 30 * time.Second
	defaultTransferTimeout = 5 * time.Minute
	// tsigFudge is the TSIG time window, in seconds (RFC 8945 recommends 300).
	tsigFudge = 300
	maxPort   = 65535
)

// defaultTSIGAlgorithm is used when a TSIG key names no algorithm.
const defaultTSIGAlgorithm = "hmac-sha256"

// tsigAlgorithms maps the supported algorithm names to miekg/dns's. HMAC-MD5
// is not offered: miekg/dns no longer supports it.
var tsigAlgorithms = map[string]string{
	"hmac-sha1":          dns.HmacSHA1,
	"hmac-sha224":        dns.HmacSHA224,
	defaultTSIGAlgorithm: dns.HmacSHA256,
	"hmac-sha384":        dns.HmacSHA384,
	"hmac-sha512":        dns.HmacSHA512,
}

// AXFRSyncer reads a zone by full zone transfer (AXFR) over TCP, signed with
// TSIG when the zone has a key.
type AXFRSyncer struct {
	DialTimeout time.Duration
	// ReadTimeout bounds the wait for each message of the transfer.
	ReadTimeout time.Duration
	// TransferTimeout bounds the whole transfer.
	TransferTimeout time.Duration
	// MaxRecords caps the records of a transfer, and again the records left
	// once CNAMEs are expanded.
	MaxRecords int
}

// NewAXFRSyncer returns an AXFRSyncer with the default limits.
func NewAXFRSyncer() *AXFRSyncer {
	return &AXFRSyncer{
		DialTimeout:     defaultDialTimeout,
		ReadTimeout:     defaultReadTimeout,
		TransferTimeout: defaultTransferTimeout,
		MaxRecords:      MaxZoneRecords,
	}
}

// serverAddress returns server as host:port, adding port 53 when it has none.
func serverAddress(server string) (string, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return "", fmt.Errorf("config.server is required")
	}
	host, port, err := net.SplitHostPort(server)
	if err != nil {
		// No port: a hostname, an IPv4 address or a bare IPv6 address.
		host, port = strings.Trim(server, "[]"), defaultDNSPort
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > maxPort {
		return "", fmt.Errorf("config.server %q has an invalid port", server)
	}
	if !validHost(host) {
		return "", fmt.Errorf("config.server %q is not a valid host or host:port", server)
	}
	return net.JoinHostPort(host, port), nil
}

// validHost reports whether host is an IP address or a DNS hostname.
func validHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if host == "" || len(host) > maxZoneNameLength {
		return false
	}
	_, ok := dns.IsDomainName(host)
	return ok && !strings.ContainsAny(host, " /\\@")
}

// tsigAlgorithm returns the miekg/dns name of a configured algorithm.
func tsigAlgorithm(name string) (string, error) {
	if name == "" {
		name = defaultTSIGAlgorithm
	}
	alg, ok := tsigAlgorithms[strings.ToLower(name)]
	if !ok {
		return "", fmt.Errorf(
			"config.tsig_algorithm %q is not supported (use hmac-sha1, hmac-sha224, hmac-sha256, "+
				"hmac-sha384 or hmac-sha512)", name)
	}
	return alg, nil
}

// Validate checks the server address and the TSIG key.
func (s *AXFRSyncer) Validate(zone *db.DNSZoneWithSecret) error {
	cfg := zone.Config
	if cfg.TenantID != "" || cfg.ClientID != "" || cfg.SubscriptionID != "" || cfg.ResourceGroup != "" {
		return fmt.Errorf("cannot use Azure DNS settings with AXFR")
	}
	if _, err := serverAddress(cfg.Server); err != nil {
		return err
	}
	if cfg.TSIGName == "" {
		if cfg.TSIGAlgorithm != "" {
			return fmt.Errorf("config.tsig_algorithm needs config.tsig_name")
		}
		if zone.Secret != "" {
			return fmt.Errorf("a secret (TSIG key) needs config.tsig_name")
		}
		return nil
	}
	if _, ok := dns.IsDomainName(cfg.TSIGName); !ok {
		return fmt.Errorf("config.tsig_name %q is not a valid key name", cfg.TSIGName)
	}
	if _, err := tsigAlgorithm(cfg.TSIGAlgorithm); err != nil {
		return err
	}
	if zone.Secret == "" {
		return fmt.Errorf("config.tsig_name needs a secret: the base64 TSIG key")
	}
	key, err := base64.StdEncoding.DecodeString(zone.Secret)
	if err != nil {
		return fmt.Errorf("the secret is not a base64 TSIG key")
	}
	// The decoder skips line breaks, so a secret of only those decodes to
	// nothing: a key no server would accept.
	if len(key) == 0 {
		return fmt.Errorf("the secret is an empty TSIG key")
	}
	return nil
}

// Sync transfers the zone and returns its records, CNAMEs resolved.
func (s *AXFRSyncer) Sync(ctx context.Context, zone *db.DNSZoneWithSecret) (*SyncResult, error) {
	if err := s.Validate(zone); err != nil {
		return nil, err
	}
	addr, _ := serverAddress(zone.Config.Server) // validated above

	ctx, cancel := context.WithTimeout(ctx, s.TransferTimeout)
	defer cancel()

	dialer := net.Dialer{Timeout: s.DialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	// Closing the connection is the only way to stop a transfer in progress:
	// it ends the read the transfer goroutine is blocked in. abort stops it
	// when its records are rejected, without ending ctx, so the error says
	// why rather than reading as a cancellation.
	xferCtx, abort := context.WithCancel(ctx)
	defer abort()
	stop := context.AfterFunc(xferCtx, func() { _ = conn.Close() })
	defer stop()

	transfer := &dns.Transfer{
		Conn:         &dns.Conn{Conn: conn},
		ReadTimeout:  s.ReadTimeout,
		WriteTimeout: s.ReadTimeout,
	}
	msg := new(dns.Msg)
	msg.SetAxfr(dns.Fqdn(zone.ZoneName))
	if zone.Config.TSIGName != "" {
		keyName := dns.CanonicalName(zone.Config.TSIGName)
		alg, _ := tsigAlgorithm(zone.Config.TSIGAlgorithm) // validated above
		msg.SetTsig(keyName, alg, tsigFudge, time.Now().Unix())
		transfer.TsigSecret = map[string]string{keyName: zone.Secret}
	}

	envelopes, err := transfer.In(msg, addr)
	if err != nil {
		_ = conn.Close()
		return nil, transferError(ctx, addr, err)
	}
	result, err := s.collect(ctx, NormalizeName(zone.ZoneName), envelopes, abort)
	if err != nil {
		return nil, transferError(ctx, addr, err)
	}
	return result, nil
}

// transferError reports a cancelled or timed-out transfer as such rather than
// as the closed connection it surfaces as.
func transferError(ctx context.Context, addr string, err error) error {
	if stderrors.Is(err, ErrTooManyRecords) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("zone transfer from %s: %w", addr, ctxErr)
	}
	return fmt.Errorf("zone transfer from %s: %w", addr, err)
}

// collect reads every envelope of a transfer of zone, always draining the
// channel so the transfer goroutine can exit. abort stops the transfer early.
func (s *AXFRSyncer) collect(
	ctx context.Context, zone string, envelopes <-chan *dns.Envelope, abort context.CancelFunc,
) (*SyncResult, error) {
	c := &axfrCollector{zone: zone, maxRecords: s.MaxRecords, records: make([]Record, 0)}
	var firstErr error
	for env := range envelopes {
		if firstErr != nil {
			continue
		}
		if env.Error != nil {
			firstErr = env.Error
			continue
		}
		for _, rr := range env.RR {
			if err := c.add(rr); err != nil {
				firstErr = err
				abort()
				break
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if !c.closed {
		return nil, fmt.Errorf("the transfer of %s ended without its closing SOA", zone)
	}
	records, err := ResolveCNAMEs(ctx, c.records, s.MaxRecords)
	if err != nil {
		return nil, err
	}
	serial := int64(c.serial)
	return &SyncResult{Serial: &serial, Records: records}, nil
}

// axfrCollector checks a transfer's framing as its records arrive — an SOA
// for the zone first and last, both with one serial, and nothing after the
// last — and keeps the records of the types a sync keeps whose owners are in
// the zone. Records owned outside the zone (glue, or records a server should
// not send) are dropped, so they cannot resolve the zone's CNAMEs.
type axfrCollector struct {
	zone       string
	maxRecords int
	count      int
	soas       int
	serial     uint32
	closed     bool
	records    []Record
}

func (c *axfrCollector) add(rr dns.RR) error {
	c.count++
	if c.count > c.maxRecords {
		return fmt.Errorf("%w: more than %d", ErrTooManyRecords, c.maxRecords)
	}
	if c.closed {
		return fmt.Errorf("the transfer of %s has records after its closing SOA", c.zone)
	}
	owner := NormalizeName(rr.Header().Name)
	if soa, ok := rr.(*dns.SOA); ok {
		return c.addSOA(owner, soa)
	}
	if c.soas == 0 {
		return fmt.Errorf("the transfer of %s does not start with its SOA", c.zone)
	}
	if !InZone(owner, c.zone) {
		return nil
	}
	if rec, ok := toRecord(rr); ok {
		c.records = append(c.records, rec)
	}
	return nil
}

// addSOA checks an SOA: the first opens the transfer, the next must repeat
// its owner and serial and closes it.
func (c *axfrCollector) addSOA(owner string, soa *dns.SOA) error {
	if owner != c.zone {
		return fmt.Errorf("the transfer of %s has an SOA for %q", c.zone, owner)
	}
	c.soas++
	if c.soas == 1 {
		c.serial = soa.Serial
		return nil
	}
	if soa.Serial != c.serial {
		return fmt.Errorf("the transfer of %s closes with SOA serial %d, not its opening serial %d",
			c.zone, soa.Serial, c.serial)
	}
	c.closed = true
	return nil
}

// ttl returns a record's TTL; RFC 2181 reads one with the top bit set as 0.
func ttl(v uint32) int {
	if v > math.MaxInt32 {
		return 0
	}
	return int(v)
}

// toRecord converts the record types a sync keeps; ok is false for others.
func toRecord(rr dns.RR) (Record, bool) {
	hdr := rr.Header()
	rec := Record{FQDN: NormalizeName(hdr.Name), TTL: ttl(hdr.Ttl)}
	switch v := rr.(type) {
	case *dns.A:
		ip, ok := netip.AddrFromSlice(v.A)
		if !ok {
			return Record{}, false
		}
		rec.Type, rec.Value = TypeA, ip.Unmap().String()
	case *dns.AAAA:
		ip, ok := netip.AddrFromSlice(v.AAAA)
		if !ok {
			return Record{}, false
		}
		rec.Type, rec.Value = TypeAAAA, ip.String()
	case *dns.CNAME:
		rec.Type, rec.Value = TypeCNAME, NormalizeName(v.Target)
	case *dns.TXT:
		// A TXT record's strings form one value (SPF, DKIM).
		rec.Type, rec.Value = TypeTXT, strings.Join(v.Txt, "")
	case *dns.SRV:
		rec.Type = TypeSRV
		rec.Value = fmt.Sprintf("%d %d %d %s", v.Priority, v.Weight, v.Port, NormalizeName(v.Target))
	default:
		return Record{}, false
	}
	return rec, true
}
