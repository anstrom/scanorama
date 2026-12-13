package daemon

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
)

// loopbackAPIConfig is an enabled API config on a free loopback port.
func loopbackAPIConfig() *config.Config {
	cfg := config.Default()
	cfg.API.Enabled = true
	cfg.API.Host = "127.0.0.1"
	cfg.API.Port = 0
	return cfg
}

func newAPIServer(t *testing.T) *api.Server {
	t.Helper()
	srv, err := api.New(loopbackAPIConfig(), nil)
	require.NoError(t, err)
	return srv
}

// A restart that lands right after launch — before the old server's Start
// has marked it running, when Stop alone is a no-op — must still leave the
// old server fully stopped, not running unpublished beside the new one.
func TestRestartAPIServer_RightAfterLaunch_LeavesNoOrphan(t *testing.T) {
	for range 10 {
		d := newTestDaemon(t)
		d.config = loopbackAPIConfig()

		old := newAPIServer(t)
		require.NoError(t, d.launchAPIServer(old))
		d.mu.RLock()
		oldRun := d.apiRun
		d.mu.RUnlock()

		require.NoError(t, d.restartAPIServer(loopbackAPIConfig()))

		waitClosed(t, oldRun.done, "the old server's Start to return")
		assert.False(t, old.IsRunning(), "the old server must not keep running")
		assert.NotSame(t, old, d.getAPIServer())

		d.cleanup()
	}
}

// A SIGHUP reload must not run on the signal goroutine: while a reload is
// stuck (here: holding reloadMu), later signals must still be handled.
func TestSIGHUP_ReloadDoesNotBlockSignalHandling(t *testing.T) {
	d := newTestDaemon(t)
	d.config = config.Default()
	d.ready.Store(true)
	d.setupSignalHandlers()
	t.Cleanup(d.cleanup)

	d.reloadMu.Lock()
	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGHUP))
	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGUSR2))

	assert.Eventually(t, func() bool { return debugModeEnabled(d) }, startStopWait, 10*time.Millisecond,
		"SIGUSR2 must be handled while the SIGHUP reload is still blocked")
	d.reloadMu.Unlock()
}

// After cleanup no reload goroutine may start.
func TestGoTracked_RefusedAfterCleanup(t *testing.T) {
	d := newTestDaemon(t)
	d.cleanup()
	assert.False(t, d.goTracked(func() { t.Error("must not run") }))
}

// run's initial launch must not start the server initAPIServer created when
// a SIGHUP during startup already launched a replacement.
func TestLaunchInitialAPIServer_SkipsWhenAlreadyReplaced(t *testing.T) {
	d := newTestDaemon(t)
	d.config = loopbackAPIConfig()
	t.Cleanup(d.cleanup)

	initial := newAPIServer(t)
	replacement := newAPIServer(t)
	require.NoError(t, d.launchAPIServer(replacement))
	d.mu.Lock()
	d.apiServer = initial // as if initAPIServer had published it
	d.mu.Unlock()

	d.launchInitialAPIServer()

	d.mu.RLock()
	run := d.apiRun
	d.mu.RUnlock()
	assert.Same(t, replacement, run.srv, "the replacement must stay the launched server")
	assert.False(t, initial.IsRunning())
}

// writeAPIConfig writes a loadable config whose API listens on host:port.
func writeAPIConfig(t *testing.T, port int) string {
	t.Helper()
	content := fmt.Sprintf(`
database:
  host: localhost
  username: testuser
  database: testdb
api:
  enabled: true
  host: 127.0.0.1
  port: %d
`, port)
	path := filepath.Join(t.TempDir(), "scanorama.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), DefaultFilePermissions))
	return path
}

// A reload whose new API port is taken must bring the API back on the old
// settings and keep the old configuration, not leave a dead server published.
func TestReload_NewPortInUse_RollsBack(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	takenPort := taken.Addr().(*net.TCPAddr).Port

	prev := loopbackAPIConfig()
	d := newTestDaemon(t)
	d.config = prev
	t.Cleanup(d.cleanup)
	require.NoError(t, d.startAPIServerWith(prev))
	first := d.getAPIServer()

	d.SetConfigPath(writeAPIConfig(t, takenPort))
	err = d.reloadConfiguration()
	require.ErrorContains(t, err, "previous configuration kept")

	assert.Same(t, prev, d.getConfig(), "the previous configuration must stay in effect")
	restored := d.getAPIServer()
	require.NotNil(t, restored, "an API server must be back")
	assert.NotSame(t, first, restored)
	assert.NotEmpty(t, restored.BoundAddress())
	assert.Eventually(t, restored.IsRunning, startStopWait, 10*time.Millisecond)
	assert.False(t, first.IsRunning(), "the original server was stopped for the swap")
}

// The happy path: the new server is bound and running on the new port, and
// the new configuration is applied.
func TestReload_NewPort_SwapsServer(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	newPort := free.Addr().(*net.TCPAddr).Port
	require.NoError(t, free.Close())

	d := newTestDaemon(t)
	d.config = loopbackAPIConfig()
	t.Cleanup(d.cleanup)
	require.NoError(t, d.startAPIServerWith(d.config))

	d.SetConfigPath(writeAPIConfig(t, newPort))
	require.NoError(t, d.reloadConfiguration())

	assert.Equal(t, newPort, d.getConfig().API.Port)
	srv := d.getAPIServer()
	require.NotNil(t, srv)
	assert.Equal(t, fmt.Sprintf("127.0.0.1:%d", newPort), srv.BoundAddress())
	assert.Eventually(t, srv.IsRunning, startStopWait, 10*time.Millisecond)
}

// A reload that overlaps shutdown must not try to bring the old server back:
// the launch was refused because the daemon is stopping, not for a reason a
// rollback could fix.
func TestRestartAPIServer_DuringShutdown_NoRollback(t *testing.T) {
	d := newTestDaemon(t)
	d.config = loopbackAPIConfig()
	t.Cleanup(d.cleanup)
	require.NoError(t, d.startAPIServerWith(d.config))

	d.cancel() // shutdown began; cleanup has not run yet

	err := d.restartAPIServer(loopbackAPIConfig())
	require.ErrorIs(t, err, errDaemonStopped)
	assert.NotContains(t, err.Error(), "restoring the previous API server")
	assert.Nil(t, d.getAPIServer())
}

// The child that fork re-executes carries daemonChildEnv and must run rather
// than fork again — even when its parent is a subreaper, not PID 1. (Were
// the check missing, fork would re-exec this test binary and os.Exit.)
func TestFork_ChildDoesNotForkAgain(t *testing.T) {
	t.Setenv(daemonChildEnv, "1")
	d := newTestDaemon(t)
	assert.NoError(t, d.fork())
}
