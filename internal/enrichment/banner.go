// Package enrichment provides post-scan host enrichment: banner grabbing, TLS
// certificate extraction, DNS resolution, and SNMP probing.
package enrichment

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	zcrypto_rsa "github.com/zmap/zcrypto/rsa"
	zcrypto_tls "github.com/zmap/zcrypto/tls"
	zcrypto_x509 "github.com/zmap/zcrypto/x509"
	"github.com/zmap/zgrab2"
	zgrabhttp_lib "github.com/zmap/zgrab2/lib/http"
	zgrabSSH "github.com/zmap/zgrab2/lib/ssh"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	bannerReadBytes          = 1024
	bannerDialTimeout        = 5 * time.Second
	bannerReadTimeout        = 3 * time.Second
	bannerConcurrency        = 10
	maxExtendedProbesPerHost = 20

	zgrabUserAgent    = "Mozilla/5.0 zgrab/0.x"
	zgrabMaxSizeKB    = 64
	zgrabMaxRedirects = 3
	zgrabNextProtos   = "h2,http/1.1"

	serviceSSH   = "ssh"
	serviceHTTP  = "http"
	serviceHTTPS = "https"
	serviceSMTP  = "smtp"
	serviceFTP   = "ftp"
	servicePOP3  = "pop3"
	serviceIMAP  = "imap"

	srvProtoTCP = "tcp"

	tlsVersionSSL30 = "SSL 3.0"
	tlsVersion10    = "TLS 1.0"
	tlsVersion11    = "TLS 1.1"
	tlsVersion12    = "TLS 1.2"
	tlsVersion13    = "TLS 1.3"
)

// versionSSL30 is the SSL 3.0 protocol version; crypto/tls dropped its constant.
const versionSSL30 uint16 = 0x0300

// tlsPorts is the set of port numbers that should receive a TLS/HTTPS probe.
var tlsPorts = map[int]bool{
	443: true, 8443: true, 465: true, 636: true,
	993: true, 995: true, 5986: true, 8883: true,
}

// These ports can require mutual TLS or speak a non-HTTP protocol.
// Collect the server certificate without sending an application request.
var certificatePorts = map[int]bool{6443: true, 10250: true, 50000: true}

// httpServices is the set of nmap service names that trigger an HTTP probe
// on non-TLS ports.
var httpServices = map[string]bool{
	serviceHTTP: true, "http-alt": true, "http-proxy": true,
	"https-alt": true, "http-mgmt": true,
}

// interestingHTTPHeaders are the response headers stored in the JSONB column.
var interestingHTTPHeaders = []string{
	"Server", "X-Powered-By", "Content-Type",
	"X-Frame-Options", "Strict-Transport-Security",
	"X-Content-Type-Options", "X-XSS-Protection",
	"Content-Security-Policy", "Location",
}

// PortInfo carries a port number and its nmap-detected service name.
type PortInfo struct {
	Number             int
	Service            string // nmap-detected service name, e.g. "http", "ssh", ""
	AllowExtendedProbe bool   // set by EnrichHosts; true when within per-host extended-probe cap
}

// BannerTarget describes a host and its open TCP ports to probe.
type BannerTarget struct {
	HostID uuid.UUID
	IP     string
	Ports  []PortInfo

	// read is the grab of the current port. Everything stored from it carries the
	// time it began and who held the address then.
	read db.EvidenceRead
}

// ServiceCatalog names the service conventionally found on a port. It backs the
// service name when neither fingerprint rules nor banner heuristics identify one.
// db.PortCatalog implements it from the port_definitions table.
type ServiceCatalog interface {
	ServiceName(ctx context.Context, port int, protocol string) string
}

// BannerGrabber grabs TCP/TLS banners from open ports and stores the results.
type BannerGrabber struct {
	repo        *db.BannerRepository
	logger      *slog.Logger
	fingerprint *Fingerprinter
	catalog     ServiceCatalog // optional; nil disables the port-catalog fallback

	// mapAddr changes the address each connection is made to. Tests set it to
	// give a listener on loopback another address; otherwise it is nil.
	mapAddr func(addr string) string

	// movedHosts has the IDs of the hosts that logMoved has logged.
	movedHosts sync.Map
}

// NewBannerGrabber creates a new BannerGrabber.
// extraFingerprintPath is an optional path to a JSON file with custom fingerprint
// rules; pass an empty string to use only the built-in rules.
func NewBannerGrabber(repo *db.BannerRepository, logger *slog.Logger, extraFingerprintPath string) *BannerGrabber {
	return &BannerGrabber{
		repo:        repo,
		logger:      logger,
		fingerprint: NewFingerprinter(extraFingerprintPath),
	}
}

// WithServiceCatalog sets the port catalog used to name services whose banner
// is not recognized, and returns g for chaining.
func (g *BannerGrabber) WithServiceCatalog(c ServiceCatalog) *BannerGrabber {
	g.catalog = c
	return g
}

// dial opens a TCP connection to a port of the scanned host.
func (g *BannerGrabber) dial(ctx context.Context, addr string) (net.Conn, error) {
	if g.mapAddr != nil {
		addr = g.mapAddr(addr)
	}
	dialer := net.Dialer{Timeout: bannerDialTimeout}
	return dialer.DialContext(ctx, "tcp", addr)
}

// EnrichHosts grabs banners for all targets concurrently.
// Errors are logged rather than returned — enrichment is best-effort.
// For each host, at most maxExtendedProbesPerHost ports with an unidentified
// service are eligible for extended protocol probing.
func (g *BannerGrabber) EnrichHosts(ctx context.Context, targets []BannerTarget) {
	if len(targets) == 0 {
		return
	}

	// Mark which unknown-service ports are within the per-host extended-probe cap.
	unknownCount := make(map[uuid.UUID]int, len(targets))
	for i := range targets {
		for j := range targets[i].Ports {
			if targets[i].Ports[j].Service == "" {
				unknownCount[targets[i].HostID]++
				if unknownCount[targets[i].HostID] <= maxExtendedProbesPerHost {
					targets[i].Ports[j].AllowExtendedProbe = true
				}
			}
		}
	}

	sem := make(chan struct{}, bannerConcurrency)
	var wg sync.WaitGroup

	for _, t := range targets {
		for _, pi := range t.Ports {
			wg.Add(1)
			sem <- struct{}{}
			go func(target BannerTarget, p PortInfo) {
				defer wg.Done()
				defer func() { <-sem }()
				g.grabOne(ctx, target, p)
			}(t, pi)
		}
	}

	wg.Wait()
}

// grabOne grabs one port. TLS ports, and ports with stored TLS data, get a TLS
// grab first (see grabTLSPort); the rest is grabbed by service (see
// grabService). A port of a service that upgrades to TLS is not: its certificate
// can come from the upgrade.
func (g *BannerGrabber) grabOne(ctx context.Context, t BannerTarget, pi PortInfo) {
	read, err := g.repo.BeginRead(ctx)
	if err != nil {
		g.logger.Warn("skipped a banner grab, its results could not be attributed to the host",
			"host_id", t.HostID, "host", t.IP, "port", pi.Number, "error", err)
		return
	}
	t.read = read
	addr := net.JoinHostPort(t.IP, strconv.Itoa(pi.Number))
	if certificatePorts[pi.Number] && g.grabTLS(ctx, t, pi.Number, addr) != tlsNotSpoken {
		return
	}
	stored := g.storedTLSData(ctx, t, pi.Number)
	if tlsPorts[pi.Number] || (stored.any() && !upgradeServices[strings.ToLower(pi.Service)]) {
		g.grabTLSPort(ctx, &plainGrab{target: t, port: pi, addr: addr, started: read.ObservedAt, stored: stored})
		return
	}
	g.grabService(ctx, t, pi, addr, stored)
}

// grabService dispatches to the appropriate grabber based on service.
// Precedence: SSH service → zgrab2 SSH (fallback to plain); HTTP service →
// zgrab2 HTTP (fallback to plain); everything else → plain TCP.
func (g *BannerGrabber) grabService(
	ctx context.Context, t BannerTarget, pi PortInfo, addr string, stored tlsData,
) {
	svc := strings.ToLower(pi.Service)
	switch {
	case svc == serviceSSH:
		if err := g.grabZGrabSSH(ctx, t, pi.Number, addr); err != nil {
			g.logger.Debug("zgrab SSH failed, falling back to plain grab",
				"host", t.IP, "port", pi.Number, "error", err)
			g.grabPlain(ctx, t, pi.Number, addr, stored)
		}

	case httpServices[svc]:
		if err := g.grabZGrabHTTP(ctx, t, pi.Number); err != nil {
			g.logger.Debug("zgrab HTTP failed, falling back to plain grab",
				"host", t.IP, "port", pi.Number, "error", err)
			g.grabPlain(ctx, t, pi.Number, addr, stored)
		}

	default:
		if pi.Service == "" && pi.AllowExtendedProbe {
			done, err := g.repo.IsExtendedProbeDone(ctx, t.HostID, pi.Number)
			if err != nil {
				g.logger.Warn("failed to check extended probe status, proceeding with probe",
					"host_id", t.HostID, "port", pi.Number, "error", err)
			}
			if !done {
				g.probeUnknown(ctx, t, pi.Number, stored)
				return
			}
		}
		g.grabPlain(ctx, t, pi.Number, addr, stored)
	}
}

// probeUnknown tries HTTP → HTTPS → SSH → plain TCP in sequence for a port
// with no nmap-identified service. Stops after the first probe that succeeds
// (returns no error). Always calls MarkExtendedProbeDone when finished so the
// sequence never repeats for this (host, port) pair.
func (g *BannerGrabber) probeUnknown(ctx context.Context, t BannerTarget, port int, stored tlsData) {
	addr := net.JoinHostPort(t.IP, strconv.Itoa(port))

	if err := g.grabZGrabHTTP(ctx, t, port); err == nil {
		g.markProbeDone(ctx, t, port)
		return
	}
	if err := g.grabZGrabHTTPS(ctx, t, port); err == nil {
		g.markProbeDone(ctx, t, port)
		return
	}
	if err := g.grabZGrabSSH(ctx, t, port, addr); err == nil {
		g.markProbeDone(ctx, t, port)
		return
	}
	g.grabPlain(ctx, t, port, addr, stored)
	g.markProbeDone(ctx, t, port)
}

// markProbeDone calls MarkExtendedProbeDone and logs a warning on failure.
// Probe results are already stored; this is best-effort bookkeeping.
func (g *BannerGrabber) markProbeDone(ctx context.Context, t BannerTarget, port int) {
	held, err := g.repo.MarkExtendedProbeDone(ctx, t.HostID, t.IP, port, t.read)
	g.logStored(t, port, "failed to mark extended probe done", held, err)
}

// logStored logs what went wrong with a write: its error, with the message
// failure, or that the host moved or has a pending MAC conflict (held is false).
func (g *BannerGrabber) logStored(t BannerTarget, port int, failure string, held bool, err error) {
	switch {
	case err != nil:
		g.logger.Warn(failure, "host_id", t.HostID, "host", t.IP, "port", port, "error", err)
	case !held:
		g.logMoved(t)
	}
}

// logMoved reports dropped answers once per host, across all its ports.
func (g *BannerGrabber) logMoved(t BannerTarget) {
	if _, logged := g.movedHosts.LoadOrStore(t.HostID, true); !logged {
		g.logger.Info("banner grab: answers dropped, the host moved or has a pending MAC conflict",
			"host_id", t.HostID, "ip", t.IP)
	}
}

// grabPlain reads the initial banner bytes from a plain TCP connection and
// stores what they, or the port alone, say about the service. On a port with
// stored TLS data, a malformed SSH identification names no service and does not
// replace an https banner.
func (g *BannerGrabber) grabPlain(
	ctx context.Context, t BannerTarget, port int, addr string, stored tlsData,
) {
	raw, connected := g.readPlainBanner(ctx, addr)
	if !connected {
		return // host/port unreachable — not an error worth logging
	}
	if stored.any() && malformedSSH(raw) {
		if !stored.httpsBanner {
			g.storePlainBanner(ctx, t, &db.PortBanner{Port: port, RawBanner: trimmedText(raw)})
		}
		return
	}
	raw = trimmedText(raw)
	// Always attempt fingerprint matching: port-only rules (Pattern="") fire even
	// when no banner was received (binary protocols that wait for the client to speak).
	svc, ver, guessed := g.identifyPlainService(ctx, port, raw)
	g.storePlainBanner(ctx, t, &db.PortBanner{
		Port: port, RawBanner: raw, Service: optionalText(svc), Version: optionalText(ver), ServiceGuessed: guessed,
	})
}

// optionalText returns a pointer to s, or nil when s is empty.
func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// trimmedText returns text without surrounding space, or nil when it is nil.
func trimmedText(text *string) *string {
	if text == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*text)
	return &trimmed
}

// readPlainBanner returns the first bytes a server sends on its own, or nil when
// it sends none in time.
func (g *BannerGrabber) readPlainBanner(ctx context.Context, addr string) (raw *string, connected bool) {
	conn, err := g.dial(ctx, addr)
	if err != nil {
		return nil, false
	}
	defer conn.Close() //nolint:errcheck

	if err := conn.SetDeadline(time.Now().Add(bannerReadTimeout)); err != nil {
		return nil, false
	}

	buf := make([]byte, bannerReadBytes)
	n, _ := conn.Read(buf) // partial reads are fine
	if n > 0 {
		s := string(buf[:n])
		raw = &s
	}
	return raw, true
}

// storePlainBanner stores the banner of a plain TCP port, unless it has neither
// text nor a service name.
func (g *BannerGrabber) storePlainBanner(ctx context.Context, t BannerTarget, banner *db.PortBanner) {
	if banner.RawBanner == nil && banner.Service == nil {
		return // nothing to store — no banner and no port-only rule matched
	}
	banner.HostID = t.HostID
	banner.Protocol = db.ProtocolTCP
	banner.Read = t.read
	held, err := g.repo.UpsertPortBanner(ctx, t.IP, banner)
	g.logStored(t, banner.Port, "failed to store port banner", held, err)
}

// identifyPlainService names the service behind a plain TCP banner. Fingerprint
// rules run first (port-only rules fire even with no banner), then banner-text
// heuristics, then — only when a banner was received — the port catalog.
// guessed is true when the name comes from the catalog or a port-only rule: it says
// what usually listens on the port, not what the banner showed.
func (g *BannerGrabber) identifyPlainService(
	ctx context.Context, port int, rawBanner *string,
) (svc, ver string, guessed bool) {
	bannerText := ""
	if rawBanner != nil {
		bannerText = *rawBanner
	}
	svc, ver, guessed = g.fingerprint.Match(port, bannerText)
	if svc != "" || rawBanner == nil {
		return svc, ver, guessed
	}
	svc, ver = parseServiceFromBanner(*rawBanner)
	if svc == "" && g.catalog != nil {
		svc = g.catalog.ServiceName(ctx, port, db.ProtocolTCP)
		return svc, "", svc != ""
	}
	return svc, ver, false
}

// grabTLS performs a TLS handshake using the stdlib, extracts certificate info,
// and stores both a banner and a certificate record. Used as fallback when the
// zgrab2 HTTPS scanner fails. It returns what the handshake showed.
func (g *BannerGrabber) grabTLS(ctx context.Context, t BannerTarget, port int, addr string) tlsOutcome {
	cs, outcome := g.dialTLS(ctx, t.IP, addr)
	if !cs.HandshakeComplete && !certificatePorts[port] {
		return outcome
	}

	if len(cs.PeerCertificates) == 0 {
		return outcome
	}

	leaf := cs.PeerCertificates[0]

	cert := &db.Certificate{
		HostID: t.HostID,
		Port:   port,
		Read:   t.read,
	}

	if leaf.Subject.CommonName != "" {
		cn := leaf.Subject.CommonName
		cert.SubjectCN = &cn
	}
	cert.SANs = leaf.DNSNames
	cert.IPSANs = leaf.IPAddresses
	cert.AuthorityKeyID = hex.EncodeToString(leaf.AuthorityKeyId)
	cert.Fingerprint = certificateFingerprint(leaf.Raw)

	if leaf.Issuer.CommonName != "" {
		issuer := leaf.Issuer.CommonName
		cert.Issuer = &issuer
	}

	cert.NotBefore = &leaf.NotBefore
	cert.NotAfter = &leaf.NotAfter

	keyType := keyTypeFromCert(leaf)
	if keyType != "" {
		cert.KeyType = &keyType
	}

	tlsVer := tlsVersionString(cs.Version)
	cert.TLSVersion = &tlsVer

	// Cipher suite from stdlib ConnectionState.
	cipherName := tls.CipherSuiteName(cs.CipherSuite)
	if cipherName != "" {
		cert.CipherSuite = &cipherName
	}

	summary := buildTLSSummary(cert)
	cert.RawBanner = &summary

	held, err := g.repo.UpsertCertificate(ctx, t.IP, cert)
	g.logStored(t, port, "failed to store certificate", held, err)

	if certificatePorts[port] {
		return outcome
	}
	// Generic service classifiers read this banner. Keep subject names out.
	serviceSummary := tlsVer
	svc := serviceHTTPS
	banner := &db.PortBanner{
		HostID:    t.HostID,
		Port:      port,
		Protocol:  db.ProtocolTCP,
		Service:   &svc,
		RawBanner: &serviceSummary,

		Read: t.read,
	}
	held, err = g.repo.UpsertPortBanner(ctx, t.IP, banner)
	g.logStored(t, port, "failed to store TLS banner", held, err)
	return outcome
}

// ── ZGrab2 scanners ──────────────────────────────────────────────────────────

// The zgrab2 HTTP scanners, shared by all banner grabs. They are built once, at
// package initialization, because building one changes the process's global
// logger (see newZGrabHTTPScanner).
var (
	zgrabPlainHTTPScanner = newZGrabHTTPScanner(false)
	zgrabHTTPSScanner     = newZGrabHTTPScanner(true)
)

// newZGrabHTTPScanner builds a zgrab2 HTTP scanner. useHTTPS controls whether
// TLS is used for the initial connection.
//
// zgrab2's Init points Go's global logger at io.Discard, which silences the log
// package and slog.Default() for the whole process. The writer is put back
// here, but lines logged by other goroutines in between are lost, so only call
// this during package initialization, never from a banner grab.
//
// It panics when zgrab2 rejects the flags. They are all fixed here, so that can
// only follow a change to them or to zgrab2.
func newZGrabHTTPScanner(useHTTPS bool) *zgrabhttp.Scanner {
	flags := &zgrabhttp.Flags{
		BaseFlags: zgrab2.BaseFlags{
			ConnectTimeout: bannerDialTimeout,
			TargetTimeout:  bannerDialTimeout + bannerReadTimeout,
		},
		// The value zgrab2 defaults to. Left empty, each scan would fill it in,
		// which is a data race between scans that share the scanner.
		TLSFlags:     zgrab2.TLSFlags{NextProtos: zgrabNextProtos},
		UseHTTPS:     useHTTPS,
		UserAgent:    zgrabUserAgent,
		MaxSize:      zgrabMaxSizeKB,
		MaxRedirects: zgrabMaxRedirects,
		Method:       "GET",
		Endpoint:     "/",
	}

	logWriter := log.Writer()
	defer log.SetOutput(logWriter)

	scanner := new(zgrabhttp.Scanner)
	if err := scanner.Init(flags); err != nil {
		panic(fmt.Sprintf("init zgrab2 HTTP scanner: %v", err))
	}
	if err := scanner.InitPerSender(0); err != nil {
		panic(fmt.Sprintf("init zgrab2 HTTP scanner per sender: %v", err))
	}
	return scanner
}

// zgrabHTTPScanner returns the shared zgrab2 HTTP scanner and a new dialer group
// for one grab. useHTTPS controls whether TLS is used for the initial
// connection. The dialer group only dials targetIP (see pinDialsToTarget).
// mapAddr is BannerGrabber.mapAddr.
func zgrabHTTPScanner(
	targetIP net.IP, useHTTPS bool, mapAddr func(string) string,
) (*zgrabhttp.Scanner, *zgrab2.DialerGroup, error) {
	scanner := zgrabPlainHTTPScanner
	if useHTTPS {
		scanner = zgrabHTTPSScanner
	}

	dialGroup, err := scanner.GetDialerGroupConfig().GetDefaultDialerGroupFromConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("get dialer group: %w", err)
	}
	if mapAddr != nil {
		mapDials(dialGroup, mapAddr)
	}
	pinDialsToTarget(dialGroup, targetIP)
	return scanner, dialGroup, nil
}

// errZGrabOffTargetDial is returned when zgrab2 tries to dial anything other
// than the scanned IP, which happens when an HTTP server redirects elsewhere.
var errZGrabOffTargetDial = errors.New("refusing to dial outside the scanned host during banner grab")

// pinDialsToTarget wraps the dialer group's L4 dialer (which the TLS dialer
// also goes through) so it only dials targetIP. Redirects can still change the
// path, scheme or port on the scanned host, but not leave it.
//
// Other IPs are refused so a scanned host can't make the daemon connect to an
// address outside the scan's targets (a cloud metadata endpoint, say) and have
// that host's response stored as its own banner.
//
// Hostnames are refused too, and must be: zgrab2 v1.0.0 resolves them through
// a package-level DNS rate limiter that only its CLI initializes
// (ValidateAndHandleFrameworkConfiguration). As a library caller, scanorama
// never initializes it, so dialing a hostname dereferences a nil *rate.Limiter
// in a goroutine of the HTTP transport, where no recover in scanorama can catch
// it, and the panic takes down the daemon. That function can't be called here
// instead: by default it reads a blocklist from $HOME/.config/zgrab2 and calls
// log.Fatal when the file is missing.
//
// targetIP is captured here because zgrab2 clears the ScanTarget's IP when it
// follows a redirect.
func pinDialsToTarget(dg *zgrab2.DialerGroup, targetIP net.IP) {
	if dg.L4Dialer == nil {
		return
	}
	l4 := dg.L4Dialer
	dg.L4Dialer = func(t *zgrab2.ScanTarget) func(ctx context.Context, network, addr string) (net.Conn, error) {
		dial := l4(t)
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("split address %q: %w", addr, err)
			}
			if ip := net.ParseIP(host); ip == nil || !ip.Equal(targetIP) {
				return nil, fmt.Errorf("%w: %s", errZGrabOffTargetDial, host)
			}
			return dial(ctx, network, addr)
		}
	}
}

// mapDials makes the dialer group's L4 dialer connect to mapAddr(addr) for addr.
func mapDials(dg *zgrab2.DialerGroup, mapAddr func(string) string) {
	l4 := dg.L4Dialer
	dg.L4Dialer = func(t *zgrab2.ScanTarget) func(ctx context.Context, network, addr string) (net.Conn, error) {
		dial := l4(t)
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dial(ctx, network, mapAddr(addr))
		}
	}
}

// scanHTTP requests / from a port using the zgrab2 HTTP module, over TLS when
// useHTTPS is set. err is non-nil when there was no response at all. scanErr is
// the error of a scan that ended early but did get a response, typically
// because of a redirect it refused to follow (see pinDialsToTarget).
func (g *BannerGrabber) scanHTTP(
	ctx context.Context, t BannerTarget, port int, useHTTPS bool,
) (results *zgrabhttp.Results, scanErr, err error) {
	ip := net.ParseIP(t.IP)
	if ip == nil {
		return nil, nil, fmt.Errorf("invalid IP: %s", t.IP)
	}
	scanner, dialGroup, err := zgrabHTTPScanner(ip, useHTTPS, g.mapAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("build scanner: %w", err)
	}
	target := &zgrab2.ScanTarget{IP: ip, Port: uint(port)}

	_, result, scanErr := scanner.Scan(ctx, dialGroup, target)
	results, ok := result.(*zgrabhttp.Results)
	keepLastRedirectResponse(results)
	if !ok || results == nil || results.Response == nil {
		if scanErr != nil {
			return nil, nil, fmt.Errorf("scan: %w", scanErr)
		}
		return nil, nil, fmt.Errorf("nil or unexpected result")
	}
	return results, scanErr, nil
}

// grabZGrabHTTPS scans a TLS port using the zgrab2 HTTP module with TLS enabled.
// Stores TLS certificate data (including cipher suite) and HTTP response fields.
func (g *BannerGrabber) grabZGrabHTTPS(ctx context.Context, t BannerTarget, port int) error {
	httpResults, scanErr, err := g.scanHTTP(ctx, t, port, true)
	if err != nil {
		return err
	}

	// Extract TLS info from the first available TLS log (initial HTTPS request).
	tlsLog := findTLSLog(ownResponses(httpResults, t.IP, port))
	if tlsLog != nil && tlsLog.HandshakeLog != nil {
		g.storeZGrabCert(ctx, t, port, tlsLog)
	}

	// Store HTTP banner regardless of TLS extraction success.
	g.storeZGrabHTTPBanner(ctx, t, port, httpResults)

	// Return the scan error only when we got absolutely nothing useful.
	if scanErr != nil && tlsLog == nil {
		return fmt.Errorf("scan: %w", scanErr)
	}
	g.logPartialZGrabScan(t, port, scanErr)
	return nil
}

// grabZGrabHTTP scans a plain-HTTP port using the zgrab2 HTTP module.
func (g *BannerGrabber) grabZGrabHTTP(ctx context.Context, t BannerTarget, port int) error {
	results, scanErr, err := g.scanHTTP(ctx, t, port, false)
	if err != nil {
		return err
	}
	g.storeZGrabHTTPBanner(ctx, t, port, results)
	g.logPartialZGrabScan(t, port, scanErr)
	return nil
}

// logPartialZGrabScan logs, at debug level, a scan error that a zgrab HTTP(S)
// grab got past by storing what it had, typically a redirect it refused to
// follow (see pinDialsToTarget). It is a no-op when scanErr is nil.
func (g *BannerGrabber) logPartialZGrabScan(t BannerTarget, port int, scanErr error) {
	if scanErr == nil {
		return
	}
	g.logger.Debug("zgrab scan ended early, stored the last response",
		"host", t.IP, "port", port, "error", scanErr)
}

// grabZGrabSSH probes an SSH port (see scanSSH) and stores its banner.
func (g *BannerGrabber) grabZGrabSSH(ctx context.Context, t BannerTarget, port int, addr string) error {
	banner, _, err := g.scanSSH(ctx, t, port, addr)
	if err != nil {
		return err
	}
	g.storeSSHBanner(ctx, t, banner)
	return nil
}

// storeSSHBanner stores a banner from scanSSH.
func (g *BannerGrabber) storeSSHBanner(ctx context.Context, t BannerTarget, banner *db.PortBanner) {
	held, err := g.repo.UpsertSSHPortData(ctx, t.IP, banner)
	g.logStored(t, banner.Port, "failed to store SSH banner", held, err)
}

// scanSSH probes an SSH port using zgrab2's SSH library and returns its banner.
// Extracts the server version string and host key fingerprint without
// attempting authentication (DontAuthenticate: true). It fails unless the
// server sent a complete line starting with "SSH-", which is returned as well.
func (g *BannerGrabber) scanSSH(
	ctx context.Context, t BannerTarget, port int, addr string,
) (banner *db.PortBanner, identification string, err error) {
	var capturedFingerprint string

	connLog := &zgrabSSH.HandshakeLog{}
	sshCfg := &zgrabSSH.ClientConfig{
		Config: zgrabSSH.Config{
			ConnLog: connLog,
		},
		DontAuthenticate: true,
		Timeout:          bannerDialTimeout,
		HostKeyCallback: func(_ string, _ net.Addr, key zgrabSSH.PublicKey) error {
			capturedFingerprint = zgrabSSH.FingerprintSHA256(key)
			return nil
		},
	}

	netConn, err := g.dial(ctx, addr)
	if err != nil {
		return nil, "", fmt.Errorf("tcp dial: %w", err)
	}
	defer netConn.Close() //nolint:errcheck

	if err := netConn.SetDeadline(time.Now().Add(bannerDialTimeout)); err != nil {
		return nil, "", fmt.Errorf("set deadline: %w", err)
	}

	sshConn, _, _, err := zgrabSSH.NewClientConn(netConn, addr, sshCfg)
	if sshConn != nil {
		_ = sshConn.Close()
	}
	// err may be non-nil when DontAuthenticate causes the server to close the
	// connection after the key exchange — we still got the data we need.
	// If neither fingerprint nor serverID were captured, the host is not SSH.
	if capturedFingerprint == "" && connLog.ServerID == nil {
		if err != nil {
			return nil, "", fmt.Errorf("ssh handshake: %w", err)
		}
		return nil, "", fmt.Errorf("ssh: connected but no SSH evidence captured")
	}

	var serverVersion string
	if connLog.ServerID != nil {
		serverVersion = connLog.ServerID.SoftwareVersion
		identification = connLog.ServerID.Raw
	}

	raw := buildSSHBanner(serverVersion, capturedFingerprint)
	svc := serviceSSH
	banner = &db.PortBanner{
		HostID:    t.HostID,
		Port:      port,
		Protocol:  db.ProtocolTCP,
		RawBanner: &raw,
		Service:   &svc,

		Read: t.read,
	}
	if serverVersion != "" {
		banner.Version = &serverVersion
	}
	if capturedFingerprint != "" {
		fp := capturedFingerprint
		banner.SSHKeyFingerprint = &fp
	}

	return banner, identification, nil
}

// ── ZGrab2 result extraction helpers ────────────────────────────────────────

// keepLastRedirectResponse makes the last redirect response the result's
// response when following a redirect failed and left Response nil, so the
// banner of a server that only redirects is still stored.
func keepLastRedirectResponse(results *zgrabhttp.Results) {
	if results == nil || results.Response != nil || len(results.RedirectResponseChain) == 0 {
		return
	}
	results.Response = results.RedirectResponseChain[len(results.RedirectResponseChain)-1]
}

// firstResponse returns the response of the scanned port itself: the first one,
// before any redirect was followed. It is nil when there was none.
func firstResponse(results *zgrabhttp.Results) *zgrabhttp_lib.Response {
	if len(results.RedirectResponseChain) > 0 {
		return results.RedirectResponseChain[0]
	}
	return results.Response
}

// ownResponses leaves out everything from the first response of another address or
// port on. A redirect can lead there, but what that endpoint sends says nothing
// about the scanned one. The first response always belongs to the scanned port.
func ownResponses(results *zgrabhttp.Results, ip string, port int) *zgrabhttp.Results {
	chain := results.RedirectResponseChain
	for i, resp := range chain {
		if i > 0 && !sentBy(resp, ip, port) {
			return &zgrabhttp.Results{Response: chain[i-1], RedirectResponseChain: chain[:i]}
		}
	}
	if len(chain) > 0 && !sentBy(results.Response, ip, port) {
		return &zgrabhttp.Results{Response: chain[len(chain)-1], RedirectResponseChain: chain}
	}
	return results
}

// sentBy reports whether a response answers a request to the given endpoint.
func sentBy(resp *zgrabhttp_lib.Response, ip string, port int) bool {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil {
		return false
	}
	u := resp.Request.URL
	uPort := u.Port()
	if uPort == "" {
		uPort = strconv.Itoa(defaultHTTPPort)
		if strings.EqualFold(u.Scheme, schemeHTTPS) {
			uPort = strconv.Itoa(defaultHTTPSPort)
		}
	}
	return uPort == strconv.Itoa(port) && net.ParseIP(ip).Equal(net.ParseIP(u.Hostname()))
}

// redirectTarget returns the URL a redirect chain ended at. That is the URL of
// the final request, unless the response is itself a redirect that wasn't
// followed (see keepLastRedirectResponse): then it is where its Location
// header points, resolved against the request URL. resp.Request.URL must be set.
func redirectTarget(resp *zgrabhttp_lib.Response) string {
	isRedirect := resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest
	if loc := resp.Header.Get("Location"); isRedirect && loc != "" {
		if u, err := resp.Request.URL.Parse(loc); err == nil {
			return u.String()
		}
	}
	return resp.Request.URL.String()
}

// findTLSLog returns the first non-nil TLSLog from an HTTP scan result,
// checking the redirect chain before the final response so that the certificate
// from the initial TLS connection is used when the server redirects.
func findTLSLog(results *zgrabhttp.Results) *zgrab2.TLSLog {
	for _, r := range results.RedirectResponseChain {
		if r.Request != nil && r.Request.TLSLog != nil {
			return r.Request.TLSLog
		}
	}
	if results.Response != nil && results.Response.Request != nil {
		return results.Response.Request.TLSLog
	}
	return nil
}

// certificateFingerprint is the SHA-256 of a DER certificate in hex, "" for none.
func certificateFingerprint(der []byte) string {
	if len(der) == 0 {
		return ""
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// populateCertFromParsed fills in leaf-certificate fields on cert from a
// parsed zcrypto x509 certificate. It is a no-op when parsed is nil.
func populateCertFromParsed(cert *db.Certificate, parsed *zcrypto_x509.Certificate) {
	if parsed == nil {
		return
	}
	if parsed.Subject.CommonName != "" {
		cn := parsed.Subject.CommonName
		cert.SubjectCN = &cn
	}
	cert.SANs = parsed.DNSNames
	cert.IPSANs = parsed.IPAddresses
	cert.AuthorityKeyID = hex.EncodeToString(parsed.AuthorityKeyId)
	if parsed.Issuer.CommonName != "" {
		issuer := parsed.Issuer.CommonName
		cert.Issuer = &issuer
	}
	cert.NotBefore = &parsed.NotBefore
	cert.NotAfter = &parsed.NotAfter
	if kt := keyTypeFromPublicKey(parsed.PublicKey); kt != "" {
		cert.KeyType = &kt
	}
}

// storeZGrabCert extracts TLS certificate and cipher suite from a zgrab2
// TLSLog and stores the result via UpsertCertificate.
func (g *BannerGrabber) storeZGrabCert(ctx context.Context, t BannerTarget, port int, tlsLog *zgrab2.TLSLog) {
	hs := tlsLog.HandshakeLog
	if hs == nil {
		return
	}

	cert := &db.Certificate{
		HostID: t.HostID,
		Port:   port,
		Read:   t.read,
	}

	// Cipher suite and negotiated TLS version from ServerHello.
	if hs.ServerHello != nil {
		cs := hs.ServerHello.CipherSuite.String()
		if cs != "" {
			cert.CipherSuite = &cs
		}
		if tlsVer := zgrabTLSVersion(hs.ServerHello); tlsVer != "" {
			cert.TLSVersion = &tlsVer
		}
	}

	// Leaf certificate from ServerCertificates.
	if hs.ServerCertificates != nil {
		populateCertFromParsed(cert, hs.ServerCertificates.Certificate.Parsed)
		cert.Fingerprint = certificateFingerprint(hs.ServerCertificates.Certificate.Raw)
	}

	summary := buildTLSSummary(cert)
	cert.RawBanner = &summary

	held, err := g.repo.UpsertCertificate(ctx, t.IP, cert)
	g.logStored(t, port, "failed to store zgrab certificate", held, err)
}

// storeZGrabHTTPBanner stores the banner of a zgrab2 HTTP result, if it has a
// response.
func (g *BannerGrabber) storeZGrabHTTPBanner(
	ctx context.Context, t BannerTarget, port int, results *zgrabhttp.Results,
) {
	if results.Response == nil {
		return
	}
	g.storeHTTPBanner(ctx, t, zgrabHTTPBanner(t, port, results))
}

// storeHTTPBanner stores a banner from zgrabHTTPBanner.
func (g *BannerGrabber) storeHTTPBanner(ctx context.Context, t BannerTarget, banner *db.PortBanner) {
	held, err := g.repo.UpsertPortBanner(ctx, t.IP, banner)
	g.logStored(t, banner.Port, "failed to store HTTP banner", held, err)
}

// zgrabHTTPBanner extracts HTTP response fields from a zgrab2 HTTP result, which
// must have a response. They are those of the last response of the scanned port
// itself: a redirect within it is followed, one to elsewhere is only recorded.
func zgrabHTTPBanner(t BannerTarget, port int, results *zgrabhttp.Results) *db.PortBanner {
	results = ownResponses(results, t.IP, port)
	resp := results.Response

	banner := &db.PortBanner{
		HostID:   t.HostID,
		Port:     port,
		Protocol: db.ProtocolTCP,
		Read:     t.read,
	}

	// HTTP status code.
	if resp.StatusCode > 0 {
		sc := int16(resp.StatusCode) //nolint:gosec // status codes are well within int16 range
		banner.HTTPStatusCode = &sc
	}

	// Where the scanned port's redirects led.
	if len(results.RedirectResponseChain) > 0 && resp.Request != nil && resp.Request.URL != nil {
		u := redirectTarget(resp)
		banner.HTTPRedirect = &u
	}

	// Selected response headers as a JSONB map.
	banner.HTTPResponseHeaders = extractHeaders(resp.Header)

	// Service identification and raw banner summary. The service is the scanned
	// port's own, not that of another port it redirected to.
	svc := serviceHTTP
	if firstResponse(results).TLS != nil {
		svc = serviceHTTPS
	}
	banner.Service = &svc

	// Server header as version if present.
	if serverHdr := resp.Header.Get("Server"); serverHdr != "" {
		banner.Version = &serverHdr
	}

	if httpTitleStatus(resp.StatusCode) {
		if title := extractHTTPTitle(resp.BodyText); title != "" {
			banner.HTTPTitle = &title
		}
	}

	raw := buildHTTPBanner(resp.StatusCode, svc, banner.HTTPTitle)
	banner.RawBanner = &raw
	return banner
}

// buildHTTPBanner returns the short banner text for an HTTP response: the
// status code and service, followed by the page title when there is one.
func buildHTTPBanner(status int, svc string, title *string) string {
	raw := svc
	if status > 0 {
		raw = fmt.Sprintf("HTTP %d %s", status, svc)
	}
	if title != nil && *title != "" {
		raw += " - " + *title
	}
	return raw
}

// extractHeaders returns a JSON-encoded map of interesting HTTP headers.
// Returns nil when no interesting headers are present.
func extractHeaders(h interface{ Get(string) string }) db.JSONB {
	m := make(map[string]string, len(interestingHTTPHeaders))
	for _, name := range interestingHTTPHeaders {
		if v := h.Get(name); v != "" {
			m[name] = v
		}
	}
	if len(m) == 0 {
		return nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return db.JSONB(data)
}

// buildSSHBanner returns a short human-readable summary string for SSH banners.
func buildSSHBanner(version, fingerprint string) string {
	switch {
	case version != "" && fingerprint != "":
		return fmt.Sprintf("SSH %s %s", version, fingerprint)
	case version != "":
		return fmt.Sprintf("SSH %s", version)
	case fingerprint != "":
		return fmt.Sprintf("SSH %s", fingerprint)
	default:
		return "SSH"
	}
}

// buildTLSSummary returns a short human-readable summary for a certificate.
func buildTLSSummary(c *db.Certificate) string {
	tlsVer := ""
	if c.TLSVersion != nil {
		tlsVer = *c.TLSVersion
	}
	cn := ""
	if c.SubjectCN != nil {
		cn = *c.SubjectCN
	}
	if len(c.SANs) > 0 {
		return fmt.Sprintf("TLS %s DNS=%s CN=%s", tlsVer, strings.Join(c.SANs, ","), cn)
	}
	return fmt.Sprintf("TLS %s CN=%s", tlsVer, cn)
}

// ── Legacy / fallback helpers ────────────────────────────────────────────────

// parseServiceFromBanner applies simple heuristics to identify the service and
// version from a raw TCP banner string. It returns "" when the text is not
// recognized; the caller falls back to the port catalog.
func parseServiceFromBanner(banner string) (service, version string) {
	b := strings.ToLower(banner)
	return parseBannerText(b, banner)
}

// parseBannerText contains the actual parsing logic, split out to keep cyclomatic
// complexity below the project limit.
func parseBannerText(lower, raw string) (service, version string) {
	switch {
	case strings.HasPrefix(lower, "ssh-"):
		parts := strings.SplitN(raw, " ", 2)
		service = serviceSSH
		if len(parts) >= 1 {
			version = strings.TrimPrefix(parts[0], "SSH-2.0-")
		}
	case strings.HasPrefix(lower, "220 ") && strings.Contains(lower, "ftp"):
		service, version = serviceFTP, raw
	case strings.HasPrefix(lower, "220 ") &&
		(strings.Contains(lower, "smtp") || strings.Contains(lower, "mail")):
		service = serviceSMTP
	case strings.HasPrefix(lower, "+ok"):
		service = servicePOP3
	case strings.HasPrefix(lower, "* ok"):
		service = serviceIMAP
	case strings.HasPrefix(lower, "http/") || strings.HasPrefix(lower, "http "):
		service = serviceHTTP
	}
	return service, version
}

// keyTypeFromCert returns a short string describing the public key algorithm
// for a stdlib x509.Certificate.
func keyTypeFromCert(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	return keyTypeFromPublicKey(cert.PublicKey)
}

// keyTypeFromPublicKey describes a public key as algorithm plus size or curve:
// "RSA-2048", "ECDSA P-256", "Ed25519". It handles stdlib and zcrypto keys
// (zcrypto has its own RSA type and wraps ECDSA keys in AugmentedECDSA) and returns "" for any other
// key type.
func keyTypeFromPublicKey(pub any) string {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA-%d", k.N.BitLen())
	case *zcrypto_rsa.PublicKey: // zcrypto parses RSA keys into its own type
		return fmt.Sprintf("RSA-%d", k.N.BitLen())
	case *ecdsa.PublicKey:
		return ecdsaKeyType(k)
	case *zcrypto_x509.AugmentedECDSA:
		return ecdsaKeyType(k.Pub)
	case ed25519.PublicKey:
		return "Ed25519"
	default:
		return ""
	}
}

// ecdsaKeyType returns "ECDSA <curve>", or "ECDSA" when the curve is unknown.
func ecdsaKeyType(k *ecdsa.PublicKey) string {
	if k == nil || k.Curve == nil || k.Params() == nil || k.Params().Name == "" {
		return "ECDSA"
	}
	return "ECDSA " + k.Params().Name
}

// zgrabTLSVersion returns the TLS version a zgrab2 handshake negotiated, in the
// same format as tlsVersionString. In TLS 1.3 ServerHello.Version is the legacy
// value 1.2; the negotiated version is in the supported_versions extension.
func zgrabTLSVersion(sh *zcrypto_tls.ServerHello) string {
	if sh == nil {
		return ""
	}
	v := sh.Version
	if sh.SupportedVersions != nil && sh.SupportedVersions.SelectedVersion != 0 {
		v = sh.SupportedVersions.SelectedVersion
	}
	if v == 0 {
		return ""
	}
	return tlsVersionString(uint16(v))
}

// tlsVersionString converts a tls.Version uint16 to a readable string.
func tlsVersionString(v uint16) string {
	switch v {
	case versionSSL30:
		return tlsVersionSSL30
	case tls.VersionTLS10:
		return tlsVersion10
	case tls.VersionTLS11:
		return tlsVersion11
	case tls.VersionTLS12:
		return tlsVersion12
	case tls.VersionTLS13:
		return tlsVersion13
	default:
		return fmt.Sprintf("TLS 0x%04X", v)
	}
}
