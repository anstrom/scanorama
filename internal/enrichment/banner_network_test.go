// Package enrichment — network-level tests for banner grabbing using
// in-process Go stdlib TCP/TLS servers (safe under -race).
package enrichment

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql/driver"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ── helpers ──────────────────────────────────────────────────────────────────

func newBannerMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, mock
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

// startTCPServer starts a test TCP server that sends banner on connect.
// Returns the address and a cleanup function.
func startTCPServer(t *testing.T, banner string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte(banner))
			}(conn)
		}
	}()

	return ln.Addr().String()
}

// startTLSServer starts a test TLS server using a self-signed cert.
// Returns the address, the self-signed cert (for assertion), and cleanup.
func startTLSServer(t *testing.T) (string, *x509.Certificate) {
	t.Helper()
	return startConfiguredTLS(t, &tls.Config{MinVersion: tls.VersionTLS12})
}
func startConfiguredTLS(t *testing.T, config *tls.Config) (string, *x509.Certificate) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test.local"},
		DNSNames:     []string{"test.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	leaf, err := x509.ParseCertificate(certDER)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	config.Certificates = []tls.Certificate{tlsCert}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte(""))
			}(conn)
		}
	}()

	return ln.Addr().String(), leaf
}

// ── parseServiceFromBanner ───────────────────────────────────────────────────

func TestParseServiceFromBanner_SSH(t *testing.T) {
	svc, _ := parseServiceFromBanner("SSH-2.0-OpenSSH_8.9")
	assert.Equal(t, "ssh", svc)
}

func TestParseServiceFromBanner_Unknown(t *testing.T) {
	svc, _ := parseServiceFromBanner("garbled data")
	assert.Equal(t, "", svc)
}

// ── NewBannerGrabber ─────────────────────────────────────────────────────────

func TestNewBannerGrabber(t *testing.T) {
	database, _ := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")
	require.NotNil(t, g)
}

// ── EnrichHosts ──────────────────────────────────────────────────────────────

func TestEnrichHosts_EmptyTargets(t *testing.T) {
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	// No DB calls should happen.
	g.EnrichHosts(context.Background(), []BannerTarget{})
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEnrichHosts_NilTargets(t *testing.T) {
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	g.EnrichHosts(context.Background(), nil)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── grabPlain ────────────────────────────────────────────────────────────────

func TestGrabPlain_ReturnsBanner(t *testing.T) {
	addr := startTCPServer(t, "SSH-2.0-OpenSSH_8.9\r\n")
	host, portStr, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	var port int
	parsePort(portStr, &port)

	hostID := uuid.New()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: hostID, IP: host, Ports: []PortInfo{{Number: port}}}
	g.grabPlain(context.Background(), target, port, addr, tlsData{})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGrabPlain_NoData_NoUpsert(t *testing.T) {
	// Server closes immediately without sending anything.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	go func() {
		conn, _ := ln.Accept()
		if conn != nil {
			conn.Close()
		}
		_ = ln.Close()
	}()

	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	parsePort(portStr, &port)

	target := BannerTarget{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port}}}
	g.grabPlain(context.Background(), target, port, addr, tlsData{})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGrabPlain_UnreachableHost(t *testing.T) {
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	target := BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}
	// Use a port that is almost certainly not listening.
	g.grabPlain(ctx, target, 19999, "127.0.0.1:19999", tlsData{})

	require.NoError(t, mock.ExpectationsWereMet())
}

// timeArg matches any time and keeps it.
type timeArg struct{ at time.Time }

func (a *timeArg) Match(v driver.Value) bool {
	at, ok := v.(time.Time)
	a.at = at
	return ok
}

// A banner counts from when its grab began: the port may be found closed, or the
// host may move, while the grab still waits for an answer.
func TestGrabOne_ObservedWhenTheGrabBegan(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan time.Time, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		accepted <- time.Now()
		_, _ = conn.Write([]byte("220 mail.example ESMTP\r\n"))
		_ = conn.Close()
	}()
	host, port := splitAddr(t, ln.Addr().String())
	database, mock := newBannerMockDB(t)
	g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")
	anyArg, observed := sqlmock.AnyArg(), &timeArg{}
	expectGrabStart(mock, false, false)
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			anyArg, host, "1:1:", anyArg, observed, // the read
			anyArg, port, "tcp", anyArg, anyArg, anyArg, anyArg,
			nil, nil, nil, nil, nil, anyArg, anyArg, false,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	before := time.Now().Truncate(time.Microsecond)
	g.EnrichHosts(t.Context(), []BannerTarget{
		{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port, Service: "smtp"}}},
	})
	require.NoError(t, mock.ExpectationsWereMet())
	assert.False(t, observed.at.Before(before))
	assert.False(t, observed.at.After(<-accepted), "not when the answer was stored")
}

// ── grabTLS ──────────────────────────────────────────────────────────────────

func TestGrabTLS_StoresCertificate(t *testing.T) {
	addr, leaf := startTLSServer(t)
	host, portStr, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	var port int
	parsePort(portStr, &port)

	hostID := uuid.New()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	mock.ExpectExec("INSERT INTO certificates").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			hostID, host, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			sqlmock.AnyArg(), port, "tcp", tlsVersion13, serviceHTTPS, false, sqlmock.AnyArg(),
			nil, nil, nil, nil, nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: hostID, IP: host, Ports: []PortInfo{{Number: port}}}
	g.grabTLS(context.Background(), target, port, addr)

	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, "test.local", leaf.Subject.CommonName)
}

// TestGrabPlain_NoBanner_PortOnlyServiceDetected verifies that port-only
// fingerprint rules fire even when the server sends no banner bytes (binary
// protocols that wait for the client to speak first, e.g. SMB, RDP).
func TestGrabPlain_NoBanner_PortOnlyServiceDetected(t *testing.T) {
	// Server closes without sending anything.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	go func() {
		conn, _ := ln.Accept()
		if conn != nil {
			conn.Close()
		}
		_ = ln.Close()
	}()

	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)

	// Use a custom fingerprinter with a port-only rule for the test port.
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	parsePort(portStr, &port)

	g := NewBannerGrabber(repo, newTestLogger(), "")
	// Inject a port-only rule for the dynamic test port via a temp file.
	extra := `[{"port":` + portStr + `,"pattern":"","service":"TestBinaryProto"}]`
	f, tmpErr := os.CreateTemp(t.TempDir(), "fp-*.json")
	require.NoError(t, tmpErr)
	_, _ = f.WriteString(extra)
	f.Close()
	g.fingerprint = NewFingerprinter(f.Name())

	// Even with no banner, the port-only rule should fire and trigger an upsert.
	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port}}}
	g.grabPlain(context.Background(), target, port, addr, tlsData{})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGrabTLS_UnreachableHost(t *testing.T) {
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	target := BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}
	g.grabTLS(ctx, target, 19998, "127.0.0.1:19998")

	require.NoError(t, mock.ExpectationsWereMet())
}

// ── extractHeaders / buildSSHBanner / keyTypeFromPublicKey ────────────────────

func TestExtractHeaders_InterestingHeaders(t *testing.T) {
	h := http.Header{
		"Server":        []string{"nginx/1.24"},
		"X-Powered-By":  []string{"PHP/8.2"},
		"Content-Type":  []string{"text/html"}, // IS in the interesting set
		"X-Custom-Junk": []string{"ignored"},   // NOT in the interesting set
	}
	data := extractHeaders(h)
	require.NotNil(t, data)
	assert.Contains(t, string(data), "Server")
	assert.Contains(t, string(data), "nginx/1.24")
	assert.Contains(t, string(data), "Content-Type")
	assert.NotContains(t, string(data), "X-Custom-Junk")
}

func TestExtractHeaders_NoInterestingHeaders(t *testing.T) {
	// None of the headers in this map are in interestingHTTPHeaders.
	h := http.Header{"X-Custom-Junk": []string{"ignored"}}
	assert.Nil(t, extractHeaders(h))
}

func TestBuildSSHBanner(t *testing.T) {
	assert.Equal(t, "SSH OpenSSH_8.9 SHA256:abc", buildSSHBanner("OpenSSH_8.9", "SHA256:abc"))
	assert.Equal(t, "SSH OpenSSH_8.9", buildSSHBanner("OpenSSH_8.9", ""))
	assert.Equal(t, "SSH SHA256:abc", buildSSHBanner("", "SHA256:abc"))
	assert.Equal(t, "SSH", buildSSHBanner("", ""))
}

func TestKeyTypeFromPublicKey(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	assert.Equal(t, "ECDSA P-256", keyTypeFromPublicKey(ecKey.Public()))
	assert.Equal(t, "", keyTypeFromPublicKey(nil))
	assert.Equal(t, "", keyTypeFromPublicKey("unknown"))
}

// ── markProbeDone ─────────────────────────────────────────────────────────────

// TestMarkProbeDone_DBError verifies that markProbeDone does not panic and
// only logs a warning when MarkExtendedProbeDone returns an error.
func TestMarkProbeDone_DBError(t *testing.T) {
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	// MarkExtendedProbeDone tries to upsert — return a DB error.
	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("db unavailable"))

	// Must not panic.
	g.recordExtendedProbe(context.Background(), BannerTarget{HostID: uuid.New(), IP: "192.0.2.7"}, 8080, "")

	require.NoError(t, mock.ExpectationsWereMet())
}

// ── grabTLSPort — fallback ───────────────────────────────────────────────────

// TestGrabOne_NoHandshakeForUpgradeServices verifies that a port with a stored
// certificate gets no TLS handshake when nmap names a service that upgrades to
// TLS: the certificate can come from the upgrade.
func TestGrabOne_NoHandshakeForUpgradeServices(t *testing.T) {
	for _, service := range []string{
		"smtp", "SMTP-proxy", "submission", "lmtp", "imap", "pop3", "ftp", "nntp", "sieve", "ldap", "globalcatLDAP",
		"postgresql", "mysql", "ms-sql-s", "vnc", "vnc-1", "xmpp", "xmpp-client", "xmpp-server", "jabber", "irc", "nut",
	} {
		t.Run(service, func(t *testing.T) {
			t.Parallel()
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })
			received := make(chan []byte, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_, _ = conn.Write([]byte("ready\r\n"))
				_ = conn.SetReadDeadline(time.Now().Add(bannerReadTimeout))
				data, _ := io.ReadAll(conn)
				received <- data
			}()
			host, port := splitAddr(t, ln.Addr().String())
			database, mock := newBannerMockDB(t)
			g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")
			expectGrabStart(mock, true, false)
			mock.ExpectExec("INSERT INTO port_banners").WillReturnResult(sqlmock.NewResult(1, 1))
			ctx, cancel := context.WithTimeout(context.Background(), bannerReadTimeout)
			defer cancel()

			g.grabOne(ctx, BannerTarget{HostID: uuid.New(), IP: host},
				PortInfo{Number: port, Service: service})

			assert.Empty(t, <-received)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// parsePort parses a decimal port string into *out.
func parsePort(s string, out *int) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return
		}
		n = n*10 + int(c-'0')
	}
	*out = n
}

func splitAddr(t *testing.T, addr string) (host string, port int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	parsePort(portStr, &port)
	return host, port
}

func TestGrabTLS_ClientCertificateRequired(t *testing.T) {
	addr, _ := startConfiguredTLS(t, &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
		ClientAuth: tls.RequireAnyClientCert})
	database, mock := newBannerMockDB(t)
	g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")
	mock.ExpectExec("INSERT INTO certificates").WillReturnResult(sqlmock.NewResult(1, 1))
	target := BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}
	require.Equal(t, tlsInconclusive, g.grabTLS(context.Background(), target, 50000, addr))
	require.NoError(t, mock.ExpectationsWereMet())
}
