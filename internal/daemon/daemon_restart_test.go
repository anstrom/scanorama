package daemon

import (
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

		d.restartAPIServer(loopbackAPIConfig())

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
