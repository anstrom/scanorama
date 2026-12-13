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
