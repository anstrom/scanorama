package daemon

import (
	"crypto/tls"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/test/helpers"
)

// tlsFiles is a certificate from a private CA and the config that serves it.
type tlsFiles struct {
	ca                *helpers.TestCA
	certFile, keyFile string
}

func newTLSFiles(t *testing.T) *tlsFiles {
	t.Helper()
	dir := t.TempDir()
	return &tlsFiles{
		ca:       helpers.NewTestCA(t),
		certFile: filepath.Join(dir, "server.crt"),
		keyFile:  filepath.Join(dir, "server.key"),
	}
}

// issue replaces the files with a new certificate.
func (f *tlsFiles) issue(t *testing.T) *big.Int {
	t.Helper()
	return f.ca.WriteServerCert(t, f.certFile, f.keyFile)
}

func (f *tlsFiles) breakCert(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(f.certFile, []byte("broken"), DefaultFilePermissions))
}

func (f *tlsFiles) config() string {
	return fmt.Sprintf("api:\n  tls:\n    enabled: true\n    cert_file: %s\n    key_file: %s\n", f.certFile, f.keyFile)
}

// requireServes waits until d's API server presents the certificate serial.
func (f *tlsFiles) requireServes(t *testing.T, d *Daemon, serial *big.Int) {
	t.Helper()
	addr := d.getAPIServer().BoundAddress()
	require.Eventually(t, func() bool {
		conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: f.ca.Pool()})
		if err != nil {
			return false
		}
		defer func() { _ = conn.Close() }()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber.Cmp(serial) == 0
	}, startStopWait, 10*time.Millisecond)
}

func TestReload_EnableTLS_ServesHTTPS(t *testing.T) {
	files := newTLSFiles(t)
	serial := files.issue(t)
	d, logged, path := newReloadDaemon(t, "")

	writeConfigBody(t, path, files.config())
	require.NoError(t, d.reloadConfiguration())

	files.requireServes(t, d, serial)
	assert.Contains(t, logged.String(), "applied: api.tls.enabled, api.tls.cert_file, api.tls.key_file\n")
}

// A certificate that cannot be loaded must not stop the running server.
func TestReload_EnableTLSWithInvalidCertificate_KeepsServer(t *testing.T) {
	files := newTLSFiles(t)
	files.issue(t)
	files.breakCert(t)
	d, _, path := newReloadDaemon(t, "")
	first, prev := d.getAPIServer(), d.getConfig()

	writeConfigBody(t, path, files.config())
	err := d.reloadConfiguration()

	require.ErrorContains(t, err, files.certFile)
	require.ErrorContains(t, err, "previous configuration kept")
	assert.Same(t, first, d.getAPIServer())
	assert.False(t, d.apiServerDown())
	assert.Same(t, prev, d.getConfig())
}

// A renewed certificate is picked up without rebuilding the server, which
// would stop its scans.
func TestReload_RenewedCertificate_IsServed(t *testing.T) {
	files := newTLSFiles(t)
	files.requireRenewal(t, "", "")
}

// The renewal also applies when a setting that needs a restart changed.
func TestReload_RenewedCertificateWithRestartOnlySetting_IsServed(t *testing.T) {
	files := newTLSFiles(t)
	files.requireRenewal(t, "logging:\n  level: debug\n", "not applied until the daemon is restarted: logging.level")
}

func (f *tlsFiles) requireRenewal(t *testing.T, extraConfig, wantLog string) {
	t.Helper()
	first := f.issue(t)
	d, logged, path := newReloadDaemon(t, f.config())
	srv := d.getAPIServer()
	f.requireServes(t, d, first)

	second := f.issue(t)
	writeConfigBody(t, path, f.config()+extraConfig)
	require.NoError(t, d.reloadConfiguration())

	f.requireServes(t, d, second)
	assert.Same(t, srv, d.getAPIServer())
	assert.Contains(t, logged.String(), "TLS certificate reloaded\n")
	assert.Contains(t, logged.String(), wantLog)
}

// With unchanged settings and a broken certificate file, the server keeps
// serving the certificate it has.
func TestReload_BrokenCertificateFile_KeepsCertificate(t *testing.T) {
	files := newTLSFiles(t)
	serial := files.issue(t)
	d, _, _ := newReloadDaemon(t, files.config())
	first := d.getAPIServer()
	files.requireServes(t, d, serial)

	files.breakCert(t)
	err := d.reloadConfiguration()

	require.ErrorContains(t, err, files.certFile)
	require.ErrorContains(t, err, "previous certificate and configuration kept")
	assert.Same(t, first, d.getAPIServer())
	files.requireServes(t, d, serial)
}

// The daemon's startup path refuses a certificate it cannot load.
func TestInitAPIServer_InvalidCertificate_Fails(t *testing.T) {
	files := newTLSFiles(t)
	files.issue(t)
	files.breakCert(t)
	d := newTestDaemon(t)
	cfg := config.Default()
	cfg.API.Host, cfg.API.Port = "127.0.0.1", 0
	cfg.API.TLS = config.TLSConfig{Enabled: true, CertFile: files.certFile, KeyFile: files.keyFile}
	d.config = cfg

	require.ErrorContains(t, d.initAPIServer(), files.certFile)
	assert.Nil(t, d.getAPIServer())
}

func TestReload_DisableTLS_ServesHTTP(t *testing.T) {
	files := newTLSFiles(t)
	serial := files.issue(t)
	d, _, path := newReloadDaemon(t, files.config())
	files.requireServes(t, d, serial)

	writeConfigBody(t, path, "")
	require.NoError(t, d.reloadConfiguration())

	require.Eventually(t, d.getAPIServer().IsRunning, startStopWait, 10*time.Millisecond)
	resp, err := http.Get("http://" + d.getAPIServer().BoundAddress() + "/api/v1/liveness")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestReload_ChangedCertificatePath_IsServed(t *testing.T) {
	files := newTLSFiles(t)
	first := files.issue(t)
	d, logged, path := newReloadDaemon(t, files.config())
	files.requireServes(t, d, first)

	files.certFile, files.keyFile = files.certFile+".new", files.keyFile+".new"
	second := files.issue(t)
	writeConfigBody(t, path, files.config())
	require.NoError(t, d.reloadConfiguration())

	files.requireServes(t, d, second)
	assert.Contains(t, logged.String(), "applied: api.tls.cert_file, api.tls.key_file\n")
}

// The restored server presents the certificate it had, also when its files no
// longer exist.
func TestReload_RollbackWithoutCertificateFiles_ServesPreviousCertificate(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	files := newTLSFiles(t)
	first := files.issue(t)
	d, logged, path := newReloadDaemon(t, files.config())
	files.requireServes(t, d, first)
	prev, addr := d.getConfig(), d.getAPIServer().BoundAddress()

	require.NoError(t, os.Remove(files.certFile))
	require.NoError(t, os.Remove(files.keyFile))
	files.certFile, files.keyFile = files.certFile+".new", files.keyFile+".new"
	files.issue(t)
	writeConfigBody(t, path, files.config())
	d.SetConfigOverride(func(c *config.Config) {
		c.API.Host, c.API.Port = "127.0.0.1", taken.Addr().(*net.TCPAddr).Port
	})
	err = d.reloadConfiguration()

	require.ErrorContains(t, err, "previous configuration kept")
	assert.Contains(t, logged.String(), "Restored API server on previous settings")
	assert.Same(t, prev, d.getConfig())
	assert.Equal(t, addr, d.getAPIServer().BoundAddress())
	files.requireServes(t, d, first)

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: files.ca.Pool()}}}
	resp, err := client.Get("https://" + addr + "/api/v1/liveness")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// An expired certificate does not replace a valid one, whether or not the
// reload also rebuilds the server.
func TestReload_ExpiredCertificate_KeepsServer(t *testing.T) {
	for name, extra := range map[string]string{"renewal": "", "rebuild": "  rate_limit_requests: 42\n"} {
		t.Run(name, func(t *testing.T) {
			files := newTLSFiles(t)
			serial := files.issue(t)
			d, _, path := newReloadDaemon(t, files.config())
			first := d.getAPIServer()
			files.requireServes(t, d, serial)

			end := time.Now().Add(-time.Hour)
			files.ca.WriteServerCertValid(t, files.certFile, files.keyFile, end.Add(-time.Hour), end)
			writeConfigBody(t, path, files.config()+extra)

			require.ErrorContains(t, d.reloadConfiguration(), "valid only from")
			assert.Same(t, first, d.getAPIServer())
			files.requireServes(t, d, serial)
		})
	}
}

// Removing ca_file, which the server does not use, keeps the server running.
func TestReload_CAFile_DoesNotRebuildServer(t *testing.T) {
	d, logged, path := newReloadDaemon(t, "api:\n  tls:\n    ca_file: /etc/scanorama/tls/ca.crt\n")
	first := d.getAPIServer()

	writeConfigBody(t, path, "")
	require.NoError(t, d.reloadConfiguration())

	assert.Same(t, first, d.getAPIServer())
	assert.Contains(t, logged.String(), "have no effect on the daemon: api.tls.ca_file\n")
}
