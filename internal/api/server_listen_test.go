package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/scanning"
)

func newListenTestServer(t *testing.T, port int) *Server {
	t.Helper()
	cfg := createTestConfig()
	cfg.API.Host = "127.0.0.1"
	cfg.API.Port = port
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	return srv
}

// Listen binds before Start, and Start then serves on that same listener.
func TestListen_StartServesOnBoundListener(t *testing.T) {
	srv := newListenTestServer(t, 0)
	assert.Empty(t, srv.BoundAddress(), "nothing bound before Listen")

	require.NoError(t, srv.Listen())
	addr := srv.BoundAddress()
	require.NotEmpty(t, addr)
	require.NoError(t, srv.Listen(), "a second Listen is a no-op")
	assert.Equal(t, addr, srv.BoundAddress())

	ctx, cancel := context.WithCancel(context.Background())
	startErr := make(chan error, 1)
	go func() { startErr <- srv.Start(ctx) }()
	require.Eventually(t, srv.IsRunning, time.Second, 10*time.Millisecond)

	resp, err := http.Get("http://" + addr + "/api/v1/health")
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "the bound listener must be served")

	cancel()
	select {
	case <-startErr:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
}

// A port conflict surfaces from Listen, before any server state changes.
func TestListen_PortInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	port := taken.Addr().(*net.TCPAddr).Port

	srv := newListenTestServer(t, port)
	assert.Error(t, srv.Listen())
	assert.Empty(t, srv.BoundAddress())
	assert.False(t, srv.IsRunning())
}

// Stop on a server that was bound but never started frees the port.
func TestStop_ReleasesUnusedListener(t *testing.T) {
	srv := newListenTestServer(t, 0)
	require.NoError(t, srv.Listen())
	addr := srv.BoundAddress()

	require.NoError(t, srv.Stop())

	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err, "the port must be free after Stop")
	_ = ln.Close()
}

// Once Stop released a Listen-bound listener, Start must fail rather than
// quietly bind the address again.
func TestStart_AfterListenerReleased_Fails(t *testing.T) {
	srv := newListenTestServer(t, 0)
	require.NoError(t, srv.Listen())
	require.NoError(t, srv.Stop())

	err := srv.Start(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "released before Start")
	assert.False(t, srv.IsRunning())
}

// Start owns the listener: Stops racing the one Start runs on cancellation
// (as a daemon restart and shutdown do) must not close it out from under
// Serve while the winning Stop is still draining.
func TestStop_ConcurrentWithCancelledStart_KeepsServing(t *testing.T) {
	for range 10 {
		srv := newListenTestServer(t, 0)
		require.NoError(t, srv.Listen())

		ctx, cancel := context.WithCancel(context.Background())
		startErr := make(chan error, 1)
		go func() { startErr <- srv.Start(ctx) }()
		require.Eventually(t, srv.IsRunning, time.Second, time.Millisecond)

		cancel()
		_ = srv.Stop()
		_ = srv.Stop()

		select {
		case err := <-startErr:
			if err != nil {
				assert.ErrorIs(t, err, http.ErrServerClosed, "Serve must end by Shutdown, not a closed listener")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Start did not return")
		}
	}
}

// When Start cannot listen (the port is taken), it must not leave the scan
// queue, scheduler or metrics updater it already launched running.
func TestStart_ListenFailure_StopsWorkers(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })

	srv := newListenTestServer(t, taken.Addr().(*net.TCPAddr).Port)
	require.NotNil(t, srv.scanQueue)

	err = srv.Start(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address already in use")
	assert.False(t, srv.IsRunning())

	assert.ErrorIs(t, srv.scanQueue.Submit(nil), scanning.ErrQueueClosed,
		"the scan queue must be stopped after a failed Start")
	srv.mu.RLock()
	assert.False(t, srv.workersRunning)
	assert.Nil(t, srv.metricsCancel, "the metrics updater must be cancelled")
	srv.mu.RUnlock()

	assert.NoError(t, srv.Stop(), "Stop after a failed Start is a no-op")
}

// If the HTTP server has already exited (so running is false) but Start has
// not yet torn its workers down, Stop must still stop them.
func TestStop_AfterHTTPServerExited_StopsWorkers(t *testing.T) {
	srv := newListenTestServer(t, 0)
	require.NotNil(t, srv.scanQueue)

	// The state Start leaves behind once the serve goroutine has returned.
	srv.scanQueue.Start(context.Background())
	srv.mu.Lock()
	srv.workersRunning = true
	srv.mu.Unlock()
	require.False(t, srv.IsRunning())

	require.NoError(t, srv.Stop())

	assert.ErrorIs(t, srv.scanQueue.Submit(nil), scanning.ErrQueueClosed,
		"Stop must stop the scan queue even when the HTTP server is gone")
	srv.mu.RLock()
	assert.False(t, srv.workersRunning)
	srv.mu.RUnlock()
}

// daemon.shutdown_timeout limits how long Stop waits for an open request. A
// request that needs longer is still answered, because the process may live on:
// a daemon reload replaces the server.
func TestStop_WaitsUpToShutdownTimeoutAndLeavesRequestOpen(t *testing.T) {
	srv := newListenTestServer(t, 0)
	srv.config.Daemon.ShutdownTimeout = 200 * time.Millisecond
	started, finish := make(chan struct{}), make(chan struct{})
	srv.router.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-finish
		w.WriteHeader(http.StatusTeapot)
	})
	require.NoError(t, srv.Listen())
	go func() { _ = srv.Start(context.Background()) }()
	require.Eventually(t, srv.IsRunning, time.Second, 10*time.Millisecond)
	status := make(chan int, 1)
	go func() {
		resp, err := http.Get("http://" + srv.BoundAddress() + "/slow")
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	<-started

	begin := time.Now()
	err := srv.Stop()
	waited := time.Since(begin)
	close(finish)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, waited, 5*time.Second)
	assert.Equal(t, http.StatusTeapot, <-status)
}

// stuckJob ignores its cancellation until finish is closed.
type stuckJob struct{ started, finish chan struct{} }

func (stuckJob) ID() string     { return "stuck" }
func (stuckJob) Type() string   { return scanning.JobTypeScan }
func (stuckJob) Target() string { return "192.0.2.1" }
func (j stuckJob) Execute(context.Context) error {
	close(j.started)
	<-j.finish
	return nil
}

// A job that is slow to return holds Stop, but not the HTTP server: after
// daemon.shutdown_timeout no new request is accepted.
func TestStop_StuckJob_RefusesRequestsAfterShutdownTimeout(t *testing.T) {
	srv := newListenTestServer(t, 0)
	srv.config.Daemon.ShutdownTimeout = 100 * time.Millisecond
	require.NoError(t, srv.Listen())
	addr := srv.BoundAddress()
	go func() { _ = srv.Start(context.Background()) }()
	require.Eventually(t, srv.IsRunning, time.Second, 10*time.Millisecond)
	job := stuckJob{started: make(chan struct{}), finish: make(chan struct{})}
	require.NoError(t, srv.scanQueue.Submit(job))
	<-job.started

	stopped := make(chan error, 1)
	go func() { stopped <- srv.Stop() }()

	assert.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	}, 5*time.Second, 20*time.Millisecond, "the listener must close at the limit")
	assert.Empty(t, stopped, "Stop must still wait for the job")

	close(job.finish)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the job")
	}
}
