// Package enrichment — unit tests for banner-grabbing helper functions.
package enrichment

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	zcrypto_x509 "github.com/zmap/zcrypto/x509"
	"github.com/zmap/zgrab2"
	zgrabhttp_lib "github.com/zmap/zgrab2/lib/http"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"

	"github.com/anstrom/scanorama/internal/db"
)

// ── parseBannerText ─────────────────────────────────────────────────────────

func TestParseBannerText_SSH(t *testing.T) {
	raw := "SSH-2.0-OpenSSH_8.9"
	svc, _ := parseBannerText("ssh-2.0-openssh_8.9", raw)
	assert.Equal(t, "ssh", svc)
}

func TestParseBannerText_FTP(t *testing.T) {
	raw := "220 FTP Server ready"
	svc, _ := parseBannerText("220 ftp server ready", raw)
	assert.Equal(t, "ftp", svc)
}

func TestParseBannerText_SMTP(t *testing.T) {
	raw := "220 mail.example.com ESMTP"
	svc, _ := parseBannerText("220 mail.example.com esmtp", raw)
	assert.Equal(t, "smtp", svc)
}

func TestParseBannerText_POP3(t *testing.T) {
	raw := "+OK POP3 ready"
	svc, _ := parseBannerText("+ok pop3 ready", raw)
	assert.Equal(t, "pop3", svc)
}

func TestParseBannerText_IMAP(t *testing.T) {
	raw := "* OK Dovecot ready"
	svc, _ := parseBannerText("* ok dovecot ready", raw)
	assert.Equal(t, "imap", svc)
}

func TestParseBannerText_HTTP(t *testing.T) {
	raw := "HTTP/1.1 200 OK"
	svc, _ := parseBannerText("http/1.1 200 ok", raw)
	assert.Equal(t, "http", svc)
}

func TestParseBannerText_Unknown(t *testing.T) {
	raw := "XYZ/3.0 custom protocol"
	svc, _ := parseBannerText("xyz/3.0 custom protocol", raw)
	assert.Equal(t, "", svc)
}

// ── keyTypeFromCert ─────────────────────────────────────────────────────────

func TestKeyTypeFromCert_RSA(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cert := &x509.Certificate{PublicKey: &key.PublicKey}
	assert.Equal(t, "RSA-2048", keyTypeFromCert(cert))
}

func TestKeyTypeFromCert_ECDSA(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{PublicKey: &key.PublicKey}
	assert.Equal(t, "ECDSA P-256", keyTypeFromCert(cert))
}

func TestKeyTypeFromCert_Nil(t *testing.T) {
	assert.Equal(t, "", keyTypeFromCert(nil))
}

func TestKeyTypeFromCert_Unknown(t *testing.T) {
	// Use a non-RSA/ECDSA public key type — a raw string satisfies interface{}.
	cert := &x509.Certificate{PublicKey: "not-a-real-key"}
	assert.Equal(t, "", keyTypeFromCert(cert))
}

// ── findTLSLog ──────────────────────────────────────────────────────────────

// TestFindTLSLog_FromRedirectChain verifies that findTLSLog returns the TLS
// log from the redirect chain before checking the final response.
func TestFindTLSLog_FromRedirectChain(t *testing.T) {
	tlsLog := &zgrab2.TLSLog{}
	results := &zgrabhttp.Results{
		RedirectResponseChain: []*zgrabhttp_lib.Response{
			{Request: &zgrabhttp_lib.Request{TLSLog: tlsLog}},
		},
		Response: &zgrabhttp_lib.Response{}, // final response has no TLS
	}
	assert.Equal(t, tlsLog, findTLSLog(results), "redirect chain TLS log should take precedence")
}

// TestFindTLSLog_NilRequestInRedirectChain verifies that a nil Request in the
// redirect chain is skipped and findTLSLog falls through to the final response.
func TestFindTLSLog_NilRequestInRedirectChain(t *testing.T) {
	tlsLog := &zgrab2.TLSLog{}
	results := &zgrabhttp.Results{
		RedirectResponseChain: []*zgrabhttp_lib.Response{
			{Request: nil}, // no request — must be skipped
		},
		Response: &zgrabhttp_lib.Response{
			Request: &zgrabhttp_lib.Request{TLSLog: tlsLog},
		},
	}
	assert.Equal(t, tlsLog, findTLSLog(results))
}

// TestFindTLSLog_NilResponse verifies that nil Response returns nil.
func TestFindTLSLog_NilResponse(t *testing.T) {
	results := &zgrabhttp.Results{Response: nil}
	assert.Nil(t, findTLSLog(results))
}

// ── tlsVersionString ────────────────────────────────────────────────────────

func TestTLSVersionString(t *testing.T) {
	cases := []struct {
		version uint16
		want    string
	}{
		{0x0300, "SSL 3.0"},
		{tls.VersionTLS10, "TLS 1.0"},
		{tls.VersionTLS11, "TLS 1.1"},
		{tls.VersionTLS12, "TLS 1.2"},
		{tls.VersionTLS13, "TLS 1.3"},
		{0x0000, fmt.Sprintf("TLS 0x%04X", 0x0000)},
		{0xABCD, fmt.Sprintf("TLS 0x%04X", 0xABCD)},
	}

	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			assert.Equal(t, tc.want, tlsVersionString(tc.version))
		})
	}
}

// ── buildTLSSummary ──────────────────────────────────────────────────────────

func TestBuildTLSSummary(t *testing.T) {
	ver := "TLS 1.2"
	cn := "example.com"

	cases := []struct {
		name string
		cert *db.Certificate
		want string
	}{
		{"both fields set", &db.Certificate{TLSVersion: &ver, SubjectCN: &cn}, "TLS TLS 1.2 CN=example.com"},
		{"nil TLSVersion", &db.Certificate{SubjectCN: &cn}, "TLS  CN=example.com"},
		{"nil SubjectCN", &db.Certificate{TLSVersion: &ver}, "TLS TLS 1.2 CN="},
		{"both nil", &db.Certificate{}, "TLS  CN="},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, buildTLSSummary(tc.cert))
		})
	}
}

// ── populateCertFromParsed ───────────────────────────────────────────────────

func TestPopulateCertFromParsed_Nil(t *testing.T) {
	cert := &db.Certificate{HostID: uuid.New()}
	populateCertFromParsed(cert, nil)
	assert.Nil(t, cert.SubjectCN)
	assert.Nil(t, cert.SANs)
	assert.Nil(t, cert.Issuer)
	assert.Nil(t, cert.NotBefore)
	assert.Nil(t, cert.NotAfter)
	assert.Nil(t, cert.KeyType)
}

func TestPopulateCertFromParsed_AllFields(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	notBefore := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	notAfter := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)

	// Construct zcrypto_x509.Certificate directly — no need for a real DER cert
	// since populateCertFromParsed only reads exported fields.
	parsed := &zcrypto_x509.Certificate{}
	parsed.IPAddresses = []net.IP{net.ParseIP("192.0.2.1"), net.ParseIP("2001:db8::1")}
	parsed.AuthorityKeyId = []byte{1, 2, 255}
	parsed.Subject.CommonName = "leaf.example.com"
	parsed.Issuer.CommonName = "root.example.com"
	parsed.DNSNames = []string{"leaf.example.com", "alt.example.com"}
	parsed.NotBefore = notBefore
	parsed.NotAfter = notAfter
	parsed.PublicKey = &key.PublicKey

	cert := &db.Certificate{HostID: uuid.New()}
	populateCertFromParsed(cert, parsed)

	require.NotNil(t, cert.SubjectCN)
	assert.Equal(t, parsed.IPAddresses, cert.IPSANs)
	assert.Equal(t, "0102ff", cert.AuthorityKeyID)
	assert.Equal(t, "leaf.example.com", *cert.SubjectCN)
	assert.Equal(t, []string{"leaf.example.com", "alt.example.com"}, cert.SANs)
	require.NotNil(t, cert.Issuer)
	assert.Equal(t, "root.example.com", *cert.Issuer)
	require.NotNil(t, cert.NotBefore)
	assert.WithinDuration(t, notBefore, *cert.NotBefore, time.Second)
	require.NotNil(t, cert.NotAfter)
	assert.WithinDuration(t, notAfter, *cert.NotAfter, time.Second)
	require.NotNil(t, cert.KeyType)
	assert.Equal(t, "RSA-2048", *cert.KeyType)
}

func TestPopulateCertFromParsed_EmptyCN_NoSubjectSet(t *testing.T) {
	parsed := &zcrypto_x509.Certificate{}
	// Subject.CommonName is zero-value ("") — SubjectCN must not be set.
	cert := &db.Certificate{HostID: uuid.New()}
	populateCertFromParsed(cert, parsed)
	assert.Nil(t, cert.SubjectCN)
	assert.Nil(t, cert.Issuer)
}

// ── pinDialsToTarget ────────────────────────────────────────────────────────

// recordingDialerGroup returns a dialer group whose L4 dialer records the
// addresses it was asked to dial and returns one end of a net.Pipe.
func recordingDialerGroup(dialed *[]string) *zgrab2.DialerGroup {
	return &zgrab2.DialerGroup{
		L4Dialer: func(_ *zgrab2.ScanTarget) func(context.Context, string, string) (net.Conn, error) {
			return func(_ context.Context, _, addr string) (net.Conn, error) {
				*dialed = append(*dialed, addr)
				client, server := net.Pipe()
				_ = server.Close()
				return client, nil
			}
		},
	}
}

// dialPinned dials addr through a dialer group pinned to target, as zgrab2
// does after a redirect: by then it has cleared the ScanTarget's IP.
func dialPinned(t *testing.T, target, addr string) ([]string, error) {
	t.Helper()
	var dialed []string
	dg := recordingDialerGroup(&dialed)
	pinDialsToTarget(t.Context(), dg, net.ParseIP(target))

	conn, err := dg.L4Dialer(&zgrab2.ScanTarget{})(context.Background(), "tcp", addr)
	if conn != nil {
		require.NoError(t, conn.Close())
	}
	return dialed, err
}

func TestPinDialsToTarget_AllowsTargetIP(t *testing.T) {
	for _, tc := range []struct{ target, addr string }{
		{"192.0.2.10", "192.0.2.10:80"},
		{"192.0.2.10", "192.0.2.10:8443"}, // another port on the same host
		{"2001:db8::1", "[2001:db8::1]:443"},
		{"192.0.2.10", "[::ffff:192.0.2.10]:80"}, // IPv4-mapped form of the target
	} {
		dialed, err := dialPinned(t, tc.target, tc.addr)
		require.NoError(t, err, tc.addr)
		assert.Equal(t, []string{tc.addr}, dialed)
	}
}

func TestPinDialsToTarget_RejectsOtherIP(t *testing.T) {
	for _, addr := range []string{"169.254.169.254:80", "192.0.2.11:80", "[2001:db8::2]:443"} {
		dialed, err := dialPinned(t, "192.0.2.10", addr)
		require.ErrorIs(t, err, errZGrabOffTargetDial, addr)
		assert.Empty(t, dialed, "the wrapped dialer must not be called for %s", addr)
	}
}

func TestPinDialsToTarget_RejectsHostname(t *testing.T) {
	dialed, err := dialPinned(t, "192.0.2.10", "example.com:443")
	require.ErrorIs(t, err, errZGrabOffTargetDial)
	assert.Empty(t, dialed, "the wrapped dialer must not be called for a hostname")
}

func TestPinDialsToTarget_RejectsPassivePorts(t *testing.T) {
	for _, addr := range []string{"192.0.2.10:9100", "192.0.2.10:9107"} {
		dialed, err := dialPinned(t, "192.0.2.10", addr)
		require.ErrorIs(t, err, errPassiveBannerPort, addr)
		assert.Empty(t, dialed)
	}
}

func TestPinDialsToTarget_RejectsMalformedAddress(t *testing.T) {
	dialed, err := dialPinned(t, "192.0.2.10", "no-port")
	require.Error(t, err)
	assert.NotErrorIs(t, err, errZGrabOffTargetDial)
	assert.Empty(t, dialed)
}

func TestPinDialsToTarget_NilL4Dialer(t *testing.T) {
	dg := &zgrab2.DialerGroup{}
	pinDialsToTarget(t.Context(), dg, net.ParseIP("192.0.2.10"))
	assert.Nil(t, dg.L4Dialer)
}

// ── keepLastRedirectResponse ────────────────────────────────────────────────

func TestKeepLastRedirectResponse_UsesLastRedirect(t *testing.T) {
	first := &zgrabhttp_lib.Response{StatusCode: 301}
	last := &zgrabhttp_lib.Response{StatusCode: 302}
	results := &zgrabhttp.Results{RedirectResponseChain: []*zgrabhttp_lib.Response{first, last}}

	keepLastRedirectResponse(results)
	assert.Same(t, last, results.Response)
}

func TestKeepLastRedirectResponse_KeepsFinalResponse(t *testing.T) {
	final := &zgrabhttp_lib.Response{StatusCode: 200}
	results := &zgrabhttp.Results{
		Response:              final,
		RedirectResponseChain: []*zgrabhttp_lib.Response{{StatusCode: 302}},
	}

	keepLastRedirectResponse(results)
	assert.Same(t, final, results.Response)
}

func TestKeepLastRedirectResponse_NoRedirects(t *testing.T) {
	results := &zgrabhttp.Results{}
	keepLastRedirectResponse(results)
	assert.Nil(t, results.Response)

	keepLastRedirectResponse(nil) // must not panic
}

// ── identifyPlainService (port-catalog fallback) ────────────────────────────

// fakeCatalog is a ServiceCatalog backed by a map that records its lookups.
type fakeCatalog struct {
	services map[int]string
	lookups  []int
}

func (f *fakeCatalog) ServiceName(_ context.Context, port int, protocol string) string {
	f.lookups = append(f.lookups, port)
	if protocol != "tcp" {
		return ""
	}
	return f.services[port]
}

func TestIdentifyPlainService_CatalogFallback(t *testing.T) {
	const unruledPort = 48123 // no built-in fingerprint rule for this port
	banner := func(s string) *string { return &s }

	tests := []struct {
		name        string
		banner      *string
		catalog     map[int]string
		wantService string
		wantGuessed bool
		wantLookups int
	}{
		{
			name:        "banner heuristics win over the catalog",
			banner:      banner("SSH-2.0-OpenSSH_9.6"),
			catalog:     map[int]string{unruledPort: "home-assistant"},
			wantService: "ssh",
			wantLookups: 0,
		},
		{
			name:        "unrecognized banner falls back to the catalog",
			banner:      banner("\x00\x01binary greeting"),
			catalog:     map[int]string{unruledPort: "home-assistant"},
			wantService: "home-assistant",
			wantGuessed: true,
			wantLookups: 1,
		},
		{
			name:        "port missing from the catalog stays unnamed",
			banner:      banner("\x00\x01binary greeting"),
			catalog:     map[int]string{},
			wantService: "",
			wantLookups: 1,
		},
		{
			name:        "no banner means no catalog guess",
			banner:      nil,
			catalog:     map[int]string{unruledPort: "home-assistant"},
			wantService: "",
			wantLookups: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cat := &fakeCatalog{services: tc.catalog}
			g := NewBannerGrabber(nil, slog.New(slog.DiscardHandler), "").WithServiceCatalog(cat)

			svc, _, guessed := g.identifyPlainService(context.Background(), unruledPort, tc.banner)
			assert.Equal(t, tc.wantService, svc)
			assert.Equal(t, tc.wantGuessed, guessed, "what the banner did not show is a guess")
			assert.Len(t, cat.lookups, tc.wantLookups)
		})
	}
}

// A port-only fingerprint rule says no more than the catalog.
func TestIdentifyPlainService_PortOnlyRule(t *testing.T) {
	g := NewBannerGrabber(nil, slog.New(slog.DiscardHandler), "")
	unrelated, own := "unrelated greeting", "5.5.5-10.6.12-MariaDB"
	for _, tc := range []struct {
		banner  *string
		guessed bool
	}{{nil, true}, {&unrelated, true}, {&own, false}} {
		svc, _, guessed := g.identifyPlainService(context.Background(), 3306, tc.banner)
		assert.Equal(t, "MySQL", svc)
		assert.Equal(t, tc.guessed, guessed)
	}
}

func TestIdentifyPlainService_NoCatalog(t *testing.T) {
	g := NewBannerGrabber(nil, slog.New(slog.DiscardHandler), "")
	banner := "\x00\x01binary greeting"
	svc, _, guessed := g.identifyPlainService(context.Background(), 48123, &banner)
	assert.Equal(t, "", svc)
	assert.False(t, guessed)
}

// An IPv6 target needs brackets in the address the grabbers dial.
func TestEnrichHosts_GrabsBannerOverIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("220 mail.example.com ESMTP\r\n"))
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	expectGrabStart(mock, false, false)
	mock.ExpectExec("INSERT INTO port_banners").WillReturnResult(sqlmock.NewResult(1, 1))
	database := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	g := NewBannerGrabber(db.NewBannerRepository(database), slog.New(slog.DiscardHandler), "")

	g.EnrichHosts(context.Background(), []BannerTarget{
		{HostID: uuid.New(), IP: "::1", Ports: []PortInfo{{Number: port, Service: "smtp"}}},
	})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTLSSummaryIncludesDNSNames(t *testing.T) {
	cn := "legacy"
	cert := &db.Certificate{SubjectCN: &cn, SANs: []string{"node", "talos.default"}}
	require.Contains(t, buildTLSSummary(cert), "DNS=node,talos.default CN=legacy")
}
