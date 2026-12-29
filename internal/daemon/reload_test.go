package daemon

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// logBuffer collects the log of a daemon whose goroutines are still running.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *logBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// newReloadDaemon returns a daemon running on the config file body, with its
// API server started when the file enables it, plus its log and the file.
func newReloadDaemon(t *testing.T, body string) (d *Daemon, logged *logBuffer, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "scanorama.yaml")
	writeConfigBody(t, path, body)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	port := freePort(t)
	loopback := func(c *config.Config) { c.API.Host, c.API.Port = "127.0.0.1", port }
	loopback(cfg)

	d = newTestDaemon(t)
	logged = &logBuffer{}
	d.logger = log.New(logged, "", 0)
	d.config = cfg
	d.SetConfigPath(path)
	d.SetConfigOverride(loopback)
	t.Cleanup(d.cleanup)
	if cfg.API.Enabled {
		require.NoError(t, d.startAPIServerWith(cfg))
	}
	return d, logged, path
}

// freePort returns a loopback port nothing listens on, so a rebuilt server can
// bind the address the stopped one released. It stays below the ephemeral range
// of Linux and macOS: the system may give a port from that range to a parallel
// test process before the daemon binds it.
func freePort(t *testing.T) int {
	t.Helper()
	const first, count, attempts = 20000, 10000, 100
	for range attempts {
		port := first + rand.IntN(count)
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			require.NoError(t, ln.Close())
			return port
		}
	}
	require.FailNow(t, "no free loopback port")
	return 0
}

const reloadDatabase = `
database:
  host: localhost
  username: testuser
  database: testdb
`

func writeConfigBody(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(reloadDatabase+body), DefaultFilePermissions))
}

// apiStatus requests an authenticated route with key and returns the status.
func apiStatus(d *Daemon, key string) int {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/status", http.NoBody)
	req.Header.Set("X-API-Key", key)
	w := httptest.NewRecorder()
	d.getAPIServer().GetRouter().ServeHTTP(w, req)
	return w.Code
}

// A key removed from the file must stop working after SIGHUP, although the
// server's address did not change.
func TestReload_RemovedAPIKey_IsRejected(t *testing.T) {
	const auth = "api:\n  auth_enabled: true\n  api_keys: [%s]\n"
	const kept, removed = "kept-key-0123456789", "removed-key-0123456789"
	d, logged, path := newReloadDaemon(t, fmt.Sprintf(auth, kept+", "+removed))
	first := d.getAPIServer()
	require.NotEqual(t, http.StatusUnauthorized, apiStatus(d, removed))

	writeConfigBody(t, path, fmt.Sprintf(auth, kept))
	require.NoError(t, d.reloadConfiguration())

	assert.NotSame(t, first, d.getAPIServer())
	assert.Equal(t, http.StatusUnauthorized, apiStatus(d, removed))
	assert.NotEqual(t, http.StatusUnauthorized, apiStatus(d, kept))
	assert.Contains(t, logged.String(), "applied: api.api_keys\n")
	assert.NotContains(t, logged.String(), kept, "the log must not hold setting values")
	assert.NotContains(t, logged.String(), removed, "the log must not hold setting values")
}

// Settings read once at startup keep their running value, are reported on
// every reload until the restart, and do not stop the API server's scans.
func TestReload_RestartOnlySetting_IsReportedAndNotApplied(t *testing.T) {
	d, logged, path := newReloadDaemon(t, "logging:\n  level: info\n")
	first := d.getAPIServer()

	writeConfigBody(t, path, "logging:\n  level: debug\ndaemon:\n  work_dir: /srv/other\n")
	for range 2 {
		logged.Reset()
		require.NoError(t, d.reloadConfiguration())
		assert.Contains(t, logged.String(),
			"not applied until the daemon is restarted: daemon.work_dir, logging.level\n")
		assert.NotContains(t, logged.String(), "Configuration reloaded")
	}
	assert.Equal(t, "info", d.getConfig().Logging.Level)
	assert.NotEqual(t, "/srv/other", d.getConfig().Daemon.WorkDir)
	assert.Same(t, first, d.getAPIServer(), "the API server must keep running")
}

// A server rebuilt by a reload must not see the new database settings while
// the pool is still connected to the old database.
func TestReload_DatabaseChange_StaysOutOfRebuiltServer(t *testing.T) {
	d, logged, path := newReloadDaemon(t, "")
	first := d.getAPIServer()

	require.NoError(t, os.WriteFile(path, []byte(`
database:
  host: localhost
  username: testuser
  database: otherdb
scanning:
  worker_pool_size: 3
`), DefaultFilePermissions))
	require.NoError(t, d.reloadConfiguration())

	assert.NotSame(t, first, d.getAPIServer())
	assert.Equal(t, 3, d.getConfig().Scanning.WorkerPoolSize)
	assert.Equal(t, "testdb", d.getConfig().Database.Database)
	assert.Contains(t, logged.String(), "applied: scanning.worker_pool_size\n")
	assert.Contains(t, logged.String(), "not applied until the daemon is restarted: database.database\n")
}

// Settings the daemon never reads are reported on the reload that changed
// them, in every section, and do not restart the API server.
func TestReload_UnusedSetting_IsReportedOnce(t *testing.T) {
	d, logged, path := newReloadDaemon(t, "")
	first := d.getAPIServer()

	writeConfigBody(t, path, `
daemon:
  daemonize: true
api:
  tls:
    ca_file: /etc/scanorama/tls/ca.pem
`)
	require.NoError(t, d.reloadConfiguration())

	assert.Same(t, first, d.getAPIServer())
	assert.Contains(t, logged.String(), "have no effect on the daemon: "+
		"daemon.daemonize, api.tls.ca_file\n")
	assert.NotContains(t, logged.String(), "Configuration reloaded")

	logged.Reset()
	require.NoError(t, d.reloadConfiguration())
	assert.Contains(t, logged.String(), "no settings changed")
}

// The running API server keeps the limit it was built with.
func TestReload_ShutdownTimeout_NeedsRestart(t *testing.T) {
	d, logged, path := newReloadDaemon(t, "")
	first, before := d.getAPIServer(), d.getConfig().Daemon.ShutdownTimeout

	writeConfigBody(t, path, "daemon:\n  shutdown_timeout: 7s\n")
	require.NoError(t, d.reloadConfiguration())

	assert.Same(t, first, d.getAPIServer())
	assert.Equal(t, before, d.getConfig().Daemon.ShutdownTimeout)
	assert.Contains(t, logged.String(), "not applied until the daemon is restarted: daemon.shutdown_timeout\n")
}

// A request that is still open when a reload has waited for
// daemon.shutdown_timeout is answered by the replaced server.
func TestReload_LongRequest_IsAnsweredByReplacedServer(t *testing.T) {
	const settings = "daemon:\n  shutdown_timeout: 200ms\napi:\n  auth_enabled: false\n"
	d, _, path := newReloadDaemon(t, settings)
	first := d.getAPIServer()
	conn, err := net.Dial("tcp", first.BoundAddress())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(startStopWait)))
	// Answering "Expect" shows that the handler is reading the body.
	_, err = io.WriteString(conn, "POST /api/v1/scans HTTP/1.1\r\nHost: localhost\r\n"+
		"Content-Type: application/json\r\nContent-Length: 1\r\nExpect: 100-continue\r\n\r\n")
	require.NoError(t, err)
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "100 Continue")
	_, err = reader.ReadString('\n') // the empty line after it
	require.NoError(t, err)

	writeConfigBody(t, path, settings+"scanning:\n  worker_pool_size: 3\n")
	require.NoError(t, d.reloadConfiguration())
	require.NotSame(t, first, d.getAPIServer())

	_, err = io.WriteString(conn, "{")
	require.NoError(t, err)
	line, err = reader.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "400 Bad Request", "the body is not valid JSON")
	_, err = io.Copy(io.Discard, reader)
	assert.NoError(t, err, "the replaced server closes the connection after its answer")
}

// oidcConfig enables OIDC with the client secret in secretFile.
func oidcConfig(secretFile string) string {
	return fmt.Sprintf(`
api:
  auth_enabled: true
  api_keys: [test-key-0123456789]
  oidc:
    enabled: true
    issuer: https://login.example.com/tenant
    client_id: scanorama
    client_secret_file: %s
    redirect_url: https://scanorama.example.com/api/v1/auth/oidc/callback
`, secretFile)
}

// Validation accepts an empty secret file, but no server can be built from
// it. The reload must fail before it stops the running server.
func TestReload_EmptyClientSecretFile_KeepsServer(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte("s3cret"), DefaultFilePermissions))
	d, _, path := newReloadDaemon(t, oidcConfig(secret))
	first, prev := d.getAPIServer(), d.getConfig()

	require.NoError(t, os.WriteFile(secret, nil, DefaultFilePermissions))
	writeConfigBody(t, path, oidcConfig(secret)+"  rate_limit_requests: 42\n")
	err := d.reloadConfiguration()

	require.ErrorContains(t, err, "client_secret_file")
	require.ErrorContains(t, err, "previous configuration kept")
	assert.Same(t, first, d.getAPIServer())
	assert.False(t, d.apiServerDown())
	assert.Same(t, prev, d.getConfig())
}

// When neither the new nor the previous server can be started, the API is
// down. Going back to the previous file must start it, although no setting
// differs from the configuration that was kept.
func TestReload_AfterFailedRollback_StartsServer(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte("s3cret"), DefaultFilePermissions))
	d, logged, path := newReloadDaemon(t, oidcConfig(secret))
	loopback := d.configOverride

	// The new server's port is taken, and the previous one needs the secret.
	require.NoError(t, os.WriteFile(secret, nil, DefaultFilePermissions))
	writeConfigBody(t, path, "")
	d.SetConfigOverride(func(c *config.Config) {
		c.API.Host, c.API.Port = "127.0.0.1", taken.Addr().(*net.TCPAddr).Port
	})
	require.ErrorContains(t, d.reloadConfiguration(), "the API is down")
	require.True(t, d.apiServerDown())

	require.NoError(t, os.WriteFile(secret, []byte("s3cret"), DefaultFilePermissions))
	writeConfigBody(t, path, oidcConfig(secret))
	d.SetConfigOverride(loopback)
	logged.Reset()
	require.NoError(t, d.reloadConfiguration())

	assert.False(t, d.apiServerDown())
	assert.Contains(t, logged.String(), "Restarting API server...")
	assert.Eventually(t, d.getAPIServer().IsRunning, startStopWait, 10*time.Millisecond)
}

// A server that stopped on its own counts as down; one that Start created and
// has not launched yet does not.
func TestAPIServerDown(t *testing.T) {
	d, _, _ := newReloadDaemon(t, "")
	assert.False(t, d.apiServerDown())

	d.mu.RLock()
	run := d.apiRun
	d.mu.RUnlock()
	d.stopAPIRun(run)
	assert.True(t, d.apiServerDown())

	d.mu.Lock()
	d.apiRun = nil
	d.mu.Unlock()
	assert.False(t, d.apiServerDown())
}

func TestReload_UnchangedFile_KeepsServer(t *testing.T) {
	d, logged, _ := newReloadDaemon(t, "")
	first := d.getAPIServer()

	require.NoError(t, d.reloadConfiguration())

	assert.Same(t, first, d.getAPIServer())
	assert.Contains(t, logged.String(), "no settings changed")
}

// Every setting needs an entry in reloadEffects, or a reload misreports it.
// The entries must also exist as settings, so a renamed key is noticed.
func TestReloadEffects_CoverEverySetting(t *testing.T) {
	known := map[string]bool{}
	cfg := reflect.ValueOf(*config.Default())
	walkSettings(cfg, cfg, "", func(key string, _, _ reflect.Value) {
		_, listed := lookupReloadEffect(key)
		assert.True(t, listed, "%s is missing from reloadEffects", key)
		for i := range key {
			if key[i] == '.' {
				known[key[:i]] = true
			}
		}
		known[key] = true
	})
	for key := range reloadEffects {
		assert.True(t, known[key], "%s is not a setting", key)
	}
}

func TestLookupReloadEffect_UnlistedNeedsRestart(t *testing.T) {
	effect, listed := lookupReloadEffect("new_section.key")
	assert.False(t, listed)
	assert.Equal(t, effectRestart, effect)
}

// `api_keys: []` and a missing api_keys mean the same.
func TestDiffConfig_NilAndEmptyListAreEqual(t *testing.T) {
	a, b := config.Default(), config.Default()
	a.API.APIKeys, b.API.APIKeys = nil, []string{}
	assert.Empty(t, diffConfig(a, b))
}
