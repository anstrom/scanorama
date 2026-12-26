package cli

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/logging"
)

// fakeServer behaves like *api.Server: Start blocks until its context ends,
// and a server that has been stopped cannot be started again.
type fakeServer struct {
	starts     atomic.Int32
	failAt     error         // returned by Start at once, if set
	failAfter  <-chan error  // returned by Start when it receives, if set
	stopResult error         // returned by Start once ctx is cancelled
	stopped    chan struct{} // closed when Start sees ctx cancelled
}

func newFakeServer() *fakeServer {
	return &fakeServer{stopped: make(chan struct{})}
}

func (f *fakeServer) Start(ctx context.Context) error {
	if f.starts.Add(1) > 1 {
		return http.ErrServerClosed
	}
	if f.failAt != nil {
		return f.failAt
	}
	select {
	case <-ctx.Done():
		close(f.stopped)
		return f.stopResult
	case err := <-f.failAfter:
		return err
	}
}

// runServe calls serveUntilSignal in a goroutine and returns its result channel.
func runServe(srv serverStarter, sigChan <-chan os.Signal) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- serveUntilSignal(srv, sigChan, logging.Default(), serveTestTimeout, func() error { return nil })
	}()
	return done
}

const serveTestTimeout = 2 * time.Second

func TestServeUntilSignal_RunsUntilSignal(t *testing.T) {
	srv := newFakeServer()
	sigChan := make(chan os.Signal, 1)
	done := runServe(srv, sigChan)

	// Well past the startup window: the server must still be serving.
	select {
	case err := <-done:
		t.Fatalf("returned before any signal: %v", err)
	case <-time.After(3 * startupSleep):
	}
	assert.Equal(t, int32(1), srv.starts.Load(), "server must be started exactly once")

	sigChan <- syscall.SIGTERM
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return after SIGTERM")
	}

	select {
	case <-srv.stopped:
	default:
		t.Fatal("server context was not cancelled on shutdown")
	}
	assert.Equal(t, int32(1), srv.starts.Load(), "shutdown must not start the server again")
}

func TestServeUntilSignal_StartFailsAtOnce(t *testing.T) {
	srv := newFakeServer()
	srv.failAt = errors.New("listen tcp 127.0.0.1:8080: bind: address already in use")

	select {
	case err := <-runServe(srv, make(chan os.Signal)):
		require.Error(t, err)
		assert.Contains(t, err.Error(), "address already in use")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return when Start failed")
	}
}

func TestServeUntilSignal_ServerFailsWhileRunning(t *testing.T) {
	srv := newFakeServer()
	fail := make(chan error, 1)
	srv.failAfter = fail
	done := runServe(srv, make(chan os.Signal))

	time.Sleep(2 * startupSleep)
	fail <- errors.New("API server failed: accept: too many open files")

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "too many open files")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return when the server failed")
	}
}

func TestServeUntilSignal_ReportsShutdownError(t *testing.T) {
	srv := newFakeServer()
	srv.stopResult = errors.New("scan queue did not drain")
	sigChan := make(chan os.Signal, 1)
	done := runServe(srv, sigChan)

	time.Sleep(2 * startupSleep)
	sigChan <- syscall.SIGINT

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "server shutdown failed")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return after SIGINT")
	}
}

// nilStarter returns nil without being asked to stop, which Start never
// should; serveUntilSignal must still report it rather than exit cleanly.
type nilStarter struct{}

func (nilStarter) Start(context.Context) error { return nil }

func TestServeUntilSignal_StartReturnsNilEarly(t *testing.T) {
	select {
	case err := <-runServe(nilStarter{}, make(chan os.Signal)):
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stopped unexpectedly")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return when Start returned nil")
	}
}

func TestServeUntilSignal_ServerClosedIsCleanStop(t *testing.T) {
	srv := newFakeServer()
	srv.stopResult = http.ErrServerClosed
	sigChan := make(chan os.Signal, 1)
	done := runServe(srv, sigChan)

	time.Sleep(2 * startupSleep)
	sigChan <- syscall.SIGTERM

	select {
	case err := <-done:
		assert.NoError(t, err, "ErrServerClosed on shutdown is a clean stop")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return after SIGTERM")
	}
}

// If the onStarted hook fails (e.g. dropping privileges), the server that is
// already up must be stopped and the hook's error returned.
func TestServeUntilSignal_OnStartedErrorStopsServer(t *testing.T) {
	srv := newFakeServer()
	done := make(chan error, 1)
	go func() {
		done <- serveUntilSignal(srv, make(chan os.Signal), logging.Default(), serveTestTimeout, func() error {
			return errors.New("failed to drop privileges: no such user")
		})
	}()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to drop privileges")
	case <-time.After(serveTestTimeout):
		t.Fatal("did not return when onStarted failed")
	}
	select {
	case <-srv.stopped:
	default:
		t.Fatal("server was left running after onStarted failed")
	}
	assert.Equal(t, int32(1), srv.starts.Load())
}
