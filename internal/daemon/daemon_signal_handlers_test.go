package daemon

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// ---------------------------------------------------------------------------
// setupSignalHandlers – SIGHUP, SIGUSR1, SIGUSR2 branches
// ---------------------------------------------------------------------------

// TestSetupSignalHandlers_SIGHUP exercises the SIGHUP branch, which calls
// reloadConfiguration.  We just verify the goroutine doesn't panic; the
// actual reload will fail (no config file) but that error is only logged.
func TestSetupSignalHandlers_SIGHUP(t *testing.T) {
	d := newSilentDaemon(t)
	d.setupSignalHandlers()

	// Give the goroutine a moment to start.
	time.Sleep(10 * time.Millisecond)

	// Send SIGHUP – this should trigger reloadConfiguration (which will error
	// because no config file exists, but must not panic).
	assert.NotPanics(t, func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(100 * time.Millisecond) // let the handler run
	})
}

// TestSetupSignalHandlers_SIGUSR1 exercises the SIGUSR1 branch (dumpStatus).
func TestSetupSignalHandlers_SIGUSR1(t *testing.T) {
	d := newSilentDaemon(t)
	d.setupSignalHandlers()

	time.Sleep(10 * time.Millisecond)

	assert.NotPanics(t, func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGUSR1)
		time.Sleep(100 * time.Millisecond)
	})
}

// TestSetupSignalHandlers_SIGUSR2 exercises the SIGUSR2 branch (toggleDebugMode).
func TestSetupSignalHandlers_SIGUSR2(t *testing.T) {
	d := newSilentDaemon(t)
	initialMode := debugModeEnabled(d)
	d.setupSignalHandlers()

	time.Sleep(10 * time.Millisecond)

	_ = syscall.Kill(os.Getpid(), syscall.SIGUSR2)
	time.Sleep(150 * time.Millisecond)

	// Debug mode should have toggled.
	assert.NotEqual(t, initialMode, debugModeEnabled(d),
		"SIGUSR2 must toggle debug mode")
}

// TestSetupSignalHandlers_SIGINT verifies SIGINT also cancels the context.
func TestSetupSignalHandlers_SIGINT(t *testing.T) {
	d := newSilentDaemon(t)
	d.setupSignalHandlers()

	done := make(chan struct{})
	go func() {
		<-d.ctx.Done()
		close(done)
	}()

	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)

	select {
	case <-done:
		// context was canceled – expected
	case <-time.After(500 * time.Millisecond):
		t.Fatal("context not canceled after SIGINT within 500 ms")
	}
}
