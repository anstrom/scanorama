// Package enrichment — grabs of ports that serve TLS, or did when last seen.
package enrichment

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	zgrabhttp_lib "github.com/zmap/zgrab2/lib/http"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	schemeHTTPS      = "https"
	defaultHTTPPort  = 80
	defaultHTTPSPort = 443
	sshIDPrefix      = "SSH-"

	// A TLS record starts with a content type, a version of which the major part
	// is 3 for SSL 3.0 and later, and a length.
	tlsRecordHeaderLen  = 5
	tlsRecordTypeFirst  = 20 // change_cipher_spec
	tlsRecordTypeLast   = 23 // application_data
	tlsRecordMajorValue = 3

	maxPort = 65535
)

// sshIdentification matches the identification line of an SSH 2.0 server (RFC
// 4253, sections 4.2 and 5.1). It has no control characters. Hyphens in the
// software version are common, although the RFC does not allow them.
var sshIdentification = regexp.MustCompile(`^SSH-(2\.0|1\.99)-[[:graph:]]+( [^[:cntrl:]]*)?$`)

// upgradeServices are the nmap names, in lower case, of services that start in
// plain text and can upgrade to TLS (STARTTLS). nmap's ssl-cert script gets
// certificates that way, so a stored one does not call for a direct handshake
// with the port.
var upgradeServices = map[string]bool{
	serviceSMTP: true, "smtp-proxy": true, "submission": true, "lmtp": true,
	serviceIMAP: true, "imap3": true, "imap-proxy": true, servicePOP3: true, "pop3-proxy": true,
	"sieve": true, "acap": true, "nntp": true, "nntp-proxy": true,
	serviceFTP: true, "ftp-proxy": true, "telnet": true,
	"ldap": true, "globalcatldap": true,
	"mysql": true, "mysqlx": true, "postgresql": true, "ms-sql-s": true,
	"xmpp": true, "xmpp-client": true, "xmpp-server": true, "jabber": true, "irc": true, "irc-proxy": true,
	"vnc": true, "vnc-1": true, "vnc-2": true, "vnc-3": true, "nut": true,
}

// tlsOutcome is what a TLS handshake attempt showed about a port.
type tlsOutcome int

const (
	// tlsNoConnection: there was no connection to try a handshake on.
	tlsNoConnection tlsOutcome = iota
	// tlsInconclusive: the handshake failed, within TLS or by a timeout, a reset
	// or a close. The port may well serve TLS.
	tlsInconclusive
	// tlsNotSpoken: the peer answered the handshake with something that is not TLS.
	tlsNotSpoken
	// tlsSpoken: the handshake succeeded.
	tlsSpoken
)

// tlsData says what is stored for a port from TLS.
type tlsData struct {
	certificate, httpsBanner bool
}

func (d tlsData) any() bool { return d.certificate || d.httpsBanner }

// plainGrab is one grab of a port that may no longer serve TLS.
type plainGrab struct {
	target   BannerTarget
	port     PortInfo
	addr     string
	started  time.Time // before anything was read from the port or the database
	stored   tlsData
	extended db.ExtendedProbe
}

// firstBytesConn keeps the first bytes received from the peer, as many as a TLS
// record header has.
type firstBytesConn struct {
	net.Conn
	first []byte
}

func (c *firstBytesConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if missing := tlsRecordHeaderLen - len(c.first); missing > 0 {
		c.first = append(c.first, b[:min(n, missing)]...)
	}
	return n, err
}

// dialTLS connects to a port of the scanned host and performs a TLS handshake.
// A peer may present its leaf before rejecting a client without a certificate.
func (g *BannerGrabber) dialTLS(ctx context.Context, ip, addr string) (tls.ConnectionState, tlsOutcome) {
	conn, err := g.dial(ctx, addr)
	if err != nil {
		return tls.ConnectionState{}, tlsNoConnection
	}
	defer conn.Close() //nolint:errcheck
	rawConn := &firstBytesConn{Conn: conn}

	// Scanner intentionally accepts any TLS version and self-signed certs so
	// it can inspect endpoints that a strict client would reject.
	tlsConn := tls.Client(rawConn, &tls.Config{ // nosemgrep
		MinVersion:         tls.VersionTLS10, // nosemgrep
		InsecureSkipVerify: true,             //nolint:gosec // nosemgrep
		ServerName:         ip,
	})
	err = tlsConn.SetDeadline(bannerDeadline(ctx, bannerDialTimeout))
	if err == nil {
		err = tlsConn.HandshakeContext(ctx)
	}
	if err != nil {
		return tlsConn.ConnectionState(), handshakeFailure(err, rawConn.first)
	}
	return tlsConn.ConnectionState(), tlsSpoken
}

// handshakeFailure classifies a failed TLS handshake by its error and the first
// bytes received from the peer.
func handshakeFailure(err error, first []byte) tlsOutcome {
	// crypto/tls sets Conn when it gives up on a record header before a version
	// is agreed on. That can be a later record, after a valid one, so the first
	// bytes decide. Without Conn the peer can still be one that speaks SSL 2.0.
	var record tls.RecordHeaderError
	if errors.As(err, &record) && record.Conn != nil &&
		len(first) >= tlsRecordHeaderLen && !isTLSRecordHeader(first) {
		return tlsNotSpoken
	}
	return tlsInconclusive
}

// isTLSRecordHeader reports whether b, of at least two bytes, starts like a TLS
// record.
func isTLSRecordHeader(b []byte) bool {
	return b[0] >= tlsRecordTypeFirst && b[0] <= tlsRecordTypeLast && b[1] == tlsRecordMajorValue
}

// storedTLSData looks up what is stored for a port from TLS. When that fails it
// answers that there is TLS data, which is then kept or replaced with care.
func (g *BannerGrabber) storedTLSData(ctx context.Context, t BannerTarget, port int) tlsData {
	certificate, httpsBanner, err := g.repo.TLSDataStored(ctx, t.HostID, port)
	if err != nil {
		g.logger.Warn("failed to look up the stored TLS data",
			"host_id", t.HostID, "port", port, "error", err)
		return tlsData{certificate: true, httpsBanner: true}
	}
	return tlsData{certificate: certificate, httpsBanner: httpsBanner}
}

// grabTLSPort grabs a port that is expected to serve TLS: by its number, or
// because TLS data is stored for it. A port that answers the handshake with
// something else is grabbed as a plain one (see grabNotTLS).
func (g *BannerGrabber) grabTLSPort(ctx context.Context, p *plainGrab) *pendingBannerGrab {
	knownTLS := p.stored.any() || p.extended.Service == serviceHTTPS
	outcome := g.grabHTTPSWithFallback(ctx, p.target, p.port.Number, p.addr)
	triedHTTP, triedSSH := false, false
	switch outcome {
	case tlsNotSpoken:
		triedSSH = strings.EqualFold(p.port.Service, serviceSSH)
		triedHTTP = !triedSSH || p.port.guessed()
		if service, handled := g.grabNotTLS(ctx, p); handled {
			if service != "" {
				g.recordChangedProbe(ctx, p, service)
			}
			return nil
		}
	case tlsNoConnection:
		return nil
	case tlsInconclusive:
		// Whatever the port says in plain text now, it may still serve TLS.
		if knownTLS && !p.extended.Reopened {
			g.keepUnconfirmedTLS(ctx, p)
			return nil
		}
		if !knownTLS {
			if tlsPorts[p.port.Number] {
				g.grabPlain(ctx, p.target, p.port.Number, p.addr, p.stored)
				return nil
			}
			return g.grabService(ctx, p)
		}
	case tlsSpoken:
		g.recordChangedProbe(ctx, p, serviceHTTPS)
		return nil
	}
	return p.pendingTLSRecheck(knownTLS, triedHTTP, triedSSH)
}

func (g *BannerGrabber) keepUnconfirmedTLS(ctx context.Context, p *plainGrab) {
	// A certificate alone can come from STARTTLS. Keep accepting passive
	// greetings in that case, while leaving identified HTTPS banners alone.
	if !p.stored.httpsBanner && p.extended.Service == "" {
		g.grabPlain(ctx, p.target, p.port.Number, p.addr, p.stored)
	}
}

func (p *plainGrab) pendingTLSRecheck(knownTLS, triedHTTP, triedSSH bool) *pendingBannerGrab {
	if (p.extended.Reopened || p.extended.Service != "") && p.port.needsExtendedProbe() {
		return &pendingBannerGrab{
			addr: p.addr, stored: p.stored, attempted: serviceHTTPS, canProbe: true,
			extended: p.extended, triedHTTP: triedHTTP, triedSSH: triedSSH, keepKnown: knownTLS,
		}
	}
	return nil
}

func (g *BannerGrabber) grabHTTPSWithFallback(ctx context.Context, t BannerTarget, port int, addr string) tlsOutcome {
	err := g.grabZGrabHTTPS(ctx, t, port)
	if err == nil {
		return tlsSpoken
	}
	g.logger.Debug("zgrab HTTPS failed, falling back to stdlib TLS",
		"host", t.IP, "port", port, "error", err)
	return g.grabTLS(ctx, t, port, addr)
}

func (g *BannerGrabber) recordChangedProbe(ctx context.Context, p *plainGrab, service string) {
	if p.extended.Reopened || (p.extended.Done && service != p.extended.Service) {
		g.recordExtendedProbe(ctx, p.target, p.port.Number, service)
	}
}

// grabNotTLS grabs a port that answered a TLS handshake with something else. The
// stored TLS data is replaced only when the port also identifies itself as plain
// HTTP or SSH, which have no upgrade to TLS. Any other service may serve the
// certificate through STARTTLS.
func (g *BannerGrabber) grabNotTLS(ctx context.Context, p *plainGrab) (string, bool) {
	isSSH := strings.EqualFold(p.port.Service, serviceSSH)
	if !isSSH {
		if service, handled := g.grabHTTPNotTLS(ctx, p); handled {
			return service, true
		}
	}
	runCheck(ctx, CheckGreeting, p.port.Number, checkAsked, "")
	raw, _ := g.readPlainBanner(ctx, p.addr)
	if isSSH || claimsSSH(raw) {
		if g.grabPlainSSH(ctx, p) {
			return serviceSSH, true
		}
	}
	if isSSH && p.port.guessed() {
		if service, handled := g.grabHTTPNotTLS(ctx, p); handled {
			return service, true
		}
	}
	if raw != nil {
		g.storeGreeting(ctx, p, raw)
	}
	return "", false
}

func (g *BannerGrabber) grabPlainSSH(ctx context.Context, p *plainGrab) bool {
	banner, identification, err := g.scanSSH(ctx, p.target, p.port.Number, p.addr)
	if err != nil || (p.stored.any() && !sshIdentification.MatchString(identification)) {
		return false
	}
	g.replaceTLSData(ctx, p, banner, g.repo.ReplaceTLSWithSSH, g.storeSSHBanner)
	return true
}

// grabHTTPNotTLS tries plain HTTP on a port that answered a TLS handshake with
// something else. Its second result reports whether HTTP answered, including
// when the response was ambiguous and the known TLS result was preserved.
func (g *BannerGrabber) grabHTTPNotTLS(ctx context.Context, p *plainGrab) (string, bool) {
	results, scanErr, err := g.scanHTTP(ctx, p.target, p.port.Number, false)
	if err != nil {
		return "", false
	}
	g.logPartialZGrabScan(p.target, p.port.Number, scanErr)
	banner := zgrabHTTPBanner(p.target, p.port.Number, results)
	switch {
	case showsPlainHTTP(ownResponses(results, p.target.IP, p.port.Number), p.port.Number):
		g.replaceTLSData(ctx, p, banner, g.repo.ReplaceTLSWithHTTP, g.storeHTTPBanner)
	case p.stored.httpsBanner || p.extended.Service == serviceHTTPS:
		g.logger.Debug("kept the TLS data of a port that points to TLS in plain HTTP",
			"host", p.target.IP, "port", p.port.Number)
		return "", true
	default:
		g.storeHTTPBanner(ctx, p.target, banner)
	}
	return serviceHTTP, true
}

// replaceTLSData stores the banner of a port that no longer serves TLS. TLS data
// stored for the port goes in the same transaction (replace): if that fails, or
// the grab is outdated, the banner is not stored either.
func (g *BannerGrabber) replaceTLSData(
	ctx context.Context, p *plainGrab, banner *db.PortBanner,
	replace func(context.Context, string, time.Time, *db.PortBanner) (db.TLSReplacement, error),
	store func(context.Context, BannerTarget, *db.PortBanner),
) {
	if !p.stored.any() {
		store(ctx, p.target, banner)
		return
	}
	log := g.logger.With("host", p.target.IP, "port", p.port.Number)
	outcome, err := replace(ctx, p.target.IP, p.started, banner)
	switch {
	case err != nil:
		log.Warn("failed to replace the TLS data of a port without TLS", "error", err)
	case outcome == db.TLSDataNewer:
		log.Info("kept a certificate read while the port was grabbed")
	case outcome == db.TLSHostMoved:
		g.logMoved(p.target)
	default:
		log.Info("replaced the TLS data of a port that no longer uses TLS")
	}
}

// claimsSSH reports whether text starts like an SSH identification line, in any
// case, as the fingerprint rules match it.
func claimsSSH(text *string) bool {
	if text == nil {
		return false
	}
	start := strings.TrimSpace(*text)
	return len(start) >= len(sshIDPrefix) && strings.EqualFold(start[:len(sshIDPrefix)], sshIDPrefix)
}

// malformedSSH reports whether text, as it was read, starts like an SSH
// identification line but does not have a complete one of SSH 2.0.
func malformedSSH(text *string) bool {
	if !claimsSSH(text) {
		return false
	}
	line, _, complete := strings.Cut(strings.TrimLeftFunc(*text, unicode.IsSpace), "\n")
	return !complete || !sshIdentification.MatchString(strings.TrimSuffix(line, "\r"))
}

// storeGreeting stores the plain greeting of a port that was expected to serve
// TLS. Its certificate stays. The port does not run what usually listens there,
// so neither a port-only fingerprint rule (LDAPS on 636) nor the port catalog
// (https on 443) may name its service; only the greeting's text can. An https
// banner stays when the text names nothing, or claims SSH: scanSSH did not
// confirm that. If TLS data is stored, a malformed SSH identification names
// nothing.
func (g *BannerGrabber) storeGreeting(ctx context.Context, p *plainGrab, raw *string) {
	port, text := p.port.Number, trimmedText(raw)
	var svc, ver string
	if !p.stored.any() || !malformedSSH(raw) {
		var guessed bool
		svc, ver, guessed = g.fingerprint.Match(port, *text)
		if guessed || svc == "" {
			svc, ver = parseServiceFromBanner(*text)
		}
	}
	runCheck(ctx, CheckGreeting, port, checkAnswered, strings.TrimSpace(svc+" "+ver))
	if p.stored.httpsBanner && (svc == "" || claimsSSH(raw)) {
		return
	}
	g.storePlainBanner(ctx, p.target, &db.PortBanner{
		Port: port, RawBanner: text, Service: optionalText(svc), Version: optionalText(ver),
	})
}

// showsPlainHTTP reports whether the answer to a plain HTTP request shows that
// the port serves plain HTTP. No response in the redirect chain may ask for TLS
// (see asksForTLS) or redirect to https on the same port.
func showsPlainHTTP(results *zgrabhttp.Results, port int) bool {
	responses := append([]*zgrabhttp_lib.Response{}, results.RedirectResponseChain...)
	if results.Response != nil {
		responses = append(responses, results.Response)
	}
	for _, r := range responses {
		if asksForTLS(r) || mayRedirectToTLS(r, port) {
			return false
		}
	}
	return len(responses) > 0
}

// asksForTLS reports whether a plain HTTP response can come from a service that
// uses TLS on the port. nginx, Apache and Go send a 400, in plain text, when a
// TLS port gets a plain request. A 101, a 426 or an Upgrade header with TLS come
// from a service that upgrades the connection (RFC 2817).
func asksForTLS(r *zgrabhttp_lib.Response) bool {
	switch r.StatusCode {
	case http.StatusBadRequest, http.StatusSwitchingProtocols, http.StatusUpgradeRequired:
		return true
	}
	for _, protocols := range r.Header.Values("Upgrade") {
		for _, protocol := range strings.Split(protocols, ",") {
			name, _, _ := strings.Cut(strings.TrimSpace(protocol), "/")
			if strings.EqualFold(name, "TLS") {
				return true
			}
		}
	}
	return false
}

// mayRedirectToTLS reports whether a response points to https on the given port,
// or to a place that cannot be read, such as a port outside 1 to 65535.
func mayRedirectToTLS(r *zgrabhttp_lib.Response, port int) bool {
	location := r.Header.Get("Location")
	if location == "" {
		return false
	}
	target, err := url.Parse(location)
	if err != nil {
		return true
	}
	if r.Request != nil && r.Request.URL != nil {
		target = r.Request.URL.ResolveReference(target)
	}
	targetPort := defaultHTTPSPort
	if target.Port() != "" {
		targetPort, err = strconv.Atoi(target.Port())
		if err != nil || targetPort < 1 || targetPort > maxPort {
			return true
		}
	}
	return strings.EqualFold(target.Scheme, schemeHTTPS) && targetPort == port
}
