package api

import (
	"context"
	"crypto/tls"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/test/helpers"
)

// newTLSTestConfig returns a configuration that serves HTTPS on a free
// loopback port, with a certificate from ca.
func newTLSTestConfig(t *testing.T, ca *helpers.TestCA) (cfg *config.Config, serial *big.Int) {
	t.Helper()
	dir := t.TempDir()
	cfg = createTestConfig()
	cfg.API.Host, cfg.API.Port = "127.0.0.1", 0
	cfg.API.TLS = config.TLSConfig{
		Enabled:  true,
		CertFile: filepath.Join(dir, "server.crt"),
		KeyFile:  filepath.Join(dir, "server.key"),
	}
	return cfg, ca.WriteServerCert(t, cfg.API.TLS.CertFile, cfg.API.TLS.KeyFile)
}

// startTestServer runs srv until the test ends and returns its address.
func startTestServer(t *testing.T, srv *Server) string {
	t.Helper()
	require.NoError(t, srv.Listen())
	runTestServer(t, srv)
	require.Eventually(t, srv.IsRunning, time.Second, 10*time.Millisecond)
	return srv.BoundAddress()
}

// runTestServer runs Start until the test ends.
func runTestServer(t *testing.T, srv *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// servedSerial returns the serial number of the certificate addr presents.
func servedSerial(t *testing.T, ca *helpers.TestCA, addr string) *big.Int {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: ca.Pool()})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber
}

func TestServer_TLSEnabled_ServesHTTPSOnly(t *testing.T) {
	ca := helpers.NewTestCA(t)
	cfg, serial := newTLSTestConfig(t, ca)
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	addr := startTestServer(t, srv)
	assert.Equal(t, serial, servedSerial(t, ca, addr))

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.Pool()}}}
	resp, err := client.Get("https://" + addr + "/api/v1/health")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	resp, err = http.Get("http://" + addr + "/api/v1/health")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, string(body), "HTTP request to an HTTPS server")
}

func TestServer_TLSEnabled_ServesWebSockets(t *testing.T) {
	ca := helpers.NewTestCA(t)
	cfg, _ := newTLSTestConfig(t, ca)
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	addr := startTestServer(t, srv)

	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{RootCAs: ca.Pool()}}
	header := http.Header{"Origin": {"https://" + addr}}
	conn, _, err := dialer.Dial("wss://"+addr+"/api/v1/ws/scans", header)
	require.NoError(t, err)
	_ = conn.Close()
}

func TestServer_TLSVersions(t *testing.T) {
	ca := helpers.NewTestCA(t)
	cfg, _ := newTLSTestConfig(t, ca)
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	addr := startTestServer(t, srv)

	for _, tt := range []struct {
		version uint16
		wantErr bool
	}{
		{tls.VersionTLS11, true},
		{tls.VersionTLS12, false},
		{tls.VersionTLS13, false},
	} {
		t.Run(tls.VersionName(tt.version), func(t *testing.T) {
			conn, err := tls.Dial("tcp", addr, &tls.Config{
				RootCAs: ca.Pool(), MinVersion: tt.version, MaxVersion: tt.version,
			})
			if tt.wantErr {
				require.ErrorContains(t, err, "protocol version")
				return
			}
			require.NoError(t, err)
			_ = conn.Close()
		})
	}
}

// Start without Listen binds the address itself.
func TestServer_TLSEnabled_StartWithoutListen(t *testing.T) {
	ca := helpers.NewTestCA(t)
	cfg, serial := newTLSTestConfig(t, ca)
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	runTestServer(t, srv)

	require.Eventually(t, func() bool { return srv.BoundAddress() != "" }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, serial, servedSerial(t, ca, srv.BoundAddress()))
}

func TestNew_TLSCertificateNotLoadable_Fails(t *testing.T) {
	cfg, _ := newTLSTestConfig(t, helpers.NewTestCA(t))
	require.NoError(t, os.Remove(cfg.API.TLS.KeyFile))

	srv, err := New(cfg, nil)
	require.ErrorContains(t, err, cfg.API.TLS.KeyFile)
	assert.Nil(t, srv)
}

func TestReloadCertificate(t *testing.T) {
	ca := helpers.NewTestCA(t)
	cfg, first := newTLSTestConfig(t, ca)
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	addr := startTestServer(t, srv)

	changed, err := srv.ReloadCertificate()
	require.NoError(t, err)
	assert.False(t, changed, "the files hold the certificate already in use")

	second := ca.WriteServerCert(t, cfg.API.TLS.CertFile, cfg.API.TLS.KeyFile)
	assert.Equal(t, first, servedSerial(t, ca, addr))
	changed, err = srv.ReloadCertificate()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, second, servedSerial(t, ca, addr))

	require.NoError(t, os.WriteFile(cfg.API.TLS.CertFile, []byte("broken"), 0o600))
	changed, err = srv.ReloadCertificate()
	require.Error(t, err)
	assert.False(t, changed)
	assert.Equal(t, second, servedSerial(t, ca, addr), "the last good certificate stays in use")
}

func TestReloadCertificate_WithoutTLS_DoesNothing(t *testing.T) {
	changed, err := newListenTestServer(t, 0).ReloadCertificate()
	require.NoError(t, err)
	assert.False(t, changed)
}

// An expired or not yet valid certificate does not replace a valid one.
func TestReloadCertificate_OutsideValidity_KeepsValidCertificate(t *testing.T) {
	now := time.Now()
	for name, dates := range map[string][2]time.Time{
		"expired":       {now.Add(-2 * time.Hour), now.Add(-time.Hour)},
		"not yet valid": {now.Add(time.Hour), now.Add(2 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			ca := helpers.NewTestCA(t)
			cfg, first := newTLSTestConfig(t, ca)
			srv, err := New(cfg, nil)
			require.NoError(t, err)
			ca.WriteServerCertValid(t, cfg.API.TLS.CertFile, cfg.API.TLS.KeyFile, dates[0], dates[1])

			changed, err := srv.ReloadCertificate()

			require.ErrorContains(t, err, "valid only from "+dates[0].UTC().Format(time.RFC3339))
			assert.False(t, changed)
			assert.Equal(t, first, srv.Certificate().Leaf.SerialNumber)
		})
	}
}

// A server starts with an expired certificate, and takes any new one when its
// own is expired. Both log a warning.
func TestExpiredCertificate_IsServedWithWarning(t *testing.T) {
	const warning = "Clients will refuse the TLS certificate"
	ca := helpers.NewTestCA(t)
	cfg, _ := newTLSTestConfig(t, ca)
	start := time.Now().Add(-3 * time.Hour)
	ca.WriteServerCertValid(t, cfg.API.TLS.CertFile, cfg.API.TLS.KeyFile, start, start.Add(time.Hour))
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, countWarnings(srv, warning))

	next := ca.WriteServerCertValid(t, cfg.API.TLS.CertFile, cfg.API.TLS.KeyFile, start, start.Add(2*time.Hour))
	changed, err := srv.ReloadCertificate()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, next, srv.Certificate().Leaf.SerialNumber)
	assert.Equal(t, 2, countWarnings(srv, warning))
}

// countWarnings returns how many warnings containing text srv has logged.
func countWarnings(srv *Server, text string) int {
	n := 0
	for _, e := range srv.ringBuffer.Recent(1000) {
		if strings.EqualFold(e.Level, "warn") && strings.Contains(e.Message, text) {
			n++
		}
	}
	return n
}

func TestNew_KeyFileMode_Warning(t *testing.T) {
	const warning = "key file is readable or writable by other users"
	for mode, want := range map[os.FileMode]int{0o600: 0, 0o640: 0, 0o644: 1, 0o602: 1} {
		t.Run(mode.String(), func(t *testing.T) {
			cfg, _ := newTLSTestConfig(t, helpers.NewTestCA(t))
			require.NoError(t, os.Chmod(cfg.API.TLS.KeyFile, mode))
			srv, err := New(cfg, nil)
			require.NoError(t, err)
			assert.Equal(t, want, countWarnings(srv, warning))
		})
	}
}

// WithCertificate replaces the configured files, which are not read.
func TestNew_WithCertificate(t *testing.T) {
	cfg, serial := newTLSTestConfig(t, helpers.NewTestCA(t))
	cert, err := cfg.API.TLS.LoadCertificate()
	require.NoError(t, err)
	require.NoError(t, os.Remove(cfg.API.TLS.CertFile))
	require.NoError(t, os.Remove(cfg.API.TLS.KeyFile))

	srv, err := New(cfg, nil, WithCertificate(cert))
	require.NoError(t, err)
	assert.Equal(t, serial, srv.Certificate().Leaf.SerialNumber)

	cfg.API.TLS.Enabled = false
	srv, err = New(cfg, nil, WithCertificate(cert))
	require.NoError(t, err)
	assert.Nil(t, srv.Certificate(), "without TLS the server stays on plain HTTP")
}

func TestHTTPErrorLog_Levels(t *testing.T) {
	srv := newListenTestServer(t, 0)
	srv.httpServer.ErrorLog.Print("http: TLS handshake error from 192.0.2.1:5000: EOF")
	srv.httpServer.ErrorLog.Print("http: Accept error: too many open files; retrying in 5ms")

	levels := map[string]string{}
	for _, e := range srv.ringBuffer.Recent(1000) {
		levels[e.Attrs["error"]] = strings.ToLower(e.Level)
	}
	assert.Equal(t, "debug", levels["http: TLS handshake error from 192.0.2.1:5000: EOF"])
	assert.Equal(t, "warn", levels["http: Accept error: too many open files; retrying in 5ms"])
}
