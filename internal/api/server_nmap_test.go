package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

// installSlowNmap makes nmapexec run, in place of nmap, a fake that writes its
// PID to the returned file and then blocks.
func installSlowNmap(t *testing.T) (pidFile string) {
	t.Helper()
	dir := t.TempDir()
	pidFile = filepath.Join(dir, "nmap.pid")
	script := "#!/bin/sh\necho $$ > \"" + pidFile + "\"\nexec sleep 300\n"
	binary := filepath.Join(dir, "nmap")
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o755))
	nmapexec.SetForTest(t, nmapexec.BinaryRunner(binary))
	return pidFile
}

// startNmap runs nmapexec.Run in the background once the fake nmap is up.
func startNmap(t *testing.T, ctx context.Context, pidFile string) <-chan error {
	t.Helper()
	_ = os.Remove(pidFile)
	done := make(chan error, 1)
	go func() {
		_, _, err := nmapexec.Run(ctx, nmap.WithTargets("127.0.0.1"))
		done <- err
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(pidFile); return err == nil },
		5*time.Second, 10*time.Millisecond, "fake nmap never started")
	return done
}

// awaitErr waits for a result from done, failing the test if none comes.
func awaitErr(t *testing.T, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal(what)
		return nil
	}
}

// startServer starts a server on a random port and returns its cancel func
// and the channel Start's result arrives on.
func startServer(t *testing.T) (stop context.CancelFunc, startErr <-chan error) {
	t.Helper()
	cfg := createTestConfig()
	cfg.API.Port = 0
	server, err := New(cfg, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		errCh <- server.Start(ctx)
	}()
	require.Eventually(t, server.IsRunning, time.Second, 10*time.Millisecond)
	t.Cleanup(func() {
		cancel()
		<-returned
	})
	return cancel, errCh
}

func TestServerShutdownKillsRunningNmap(t *testing.T) {
	pidFile := installSlowNmap(t)
	t.Cleanup(nmapexec.Resume)

	stop, startErr := startServer(t)

	// Like a discovery job launched under context.Background(): nothing but
	// the server's shutdown can stop it.
	nmapDone := startNmap(t, context.Background(), pidFile)

	stop() // what serveUntilSignal and the daemon do on SIGTERM/SIGINT

	assert.ErrorIs(t, awaitErr(t, nmapDone, "server shutdown left nmap running"), nmapexec.ErrHalted)
	assert.NoError(t, awaitErr(t, startErr, "Start did not return after shutdown"))

	// After shutdown, a straggler (say a discovery goroutine a cron job left
	// behind) must not start nmap while the process is exiting.
	_ = os.Remove(pidFile)
	_, _, err := nmapexec.Run(context.Background(), nmap.WithTargets("127.0.0.1"))
	assert.ErrorIs(t, err, nmapexec.ErrHalted)
	_, statErr := os.Stat(pidFile)
	assert.True(t, os.IsNotExist(statErr), "nmap started after shutdown")

	// A server started again in the same process (a daemon restart) can
	// run nmap.
	startServer(t)
	runCtx, cancelRun := context.WithCancel(context.Background())
	nmapDone = startNmap(t, runCtx, pidFile)
	cancelRun()
	assert.ErrorIs(t, awaitErr(t, nmapDone, "nmap did not stop on cancel"), nmap.ErrScanInterrupt)
}
