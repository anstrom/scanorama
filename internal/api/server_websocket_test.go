package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// http.Server.Shutdown does not touch hijacked connections, so Stop has to
// drop WebSocket clients and stop the hub itself.
func TestServer_Stop_ClosesWebSocketClients(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.Port = 0
	server, err := New(cfg, nil)
	require.NoError(t, err)
	require.NotNil(t, server.websocket)

	require.NoError(t, server.Listen())
	go func() { _ = server.Start(context.Background()) }()
	require.Eventually(t, server.IsRunning, 2*time.Second, 10*time.Millisecond)

	addr := server.BoundAddress()
	conn, resp, err := websocket.DefaultDialer.Dial(
		fmt.Sprintf("ws://%s/api/v1/ws", addr), http.Header{"Origin": {"http://" + addr}})
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, server.Stop())

	// A connection Stop left open would only fail when the deadline expires.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, _, readErr := conn.ReadMessage()
	require.Error(t, readErr)
	var netErr net.Error
	if errors.As(readErr, &netErr) {
		assert.False(t, netErr.Timeout(), "connection should be closed by Stop, not left open")
	}
}

// The daemon stops servers it never started (a failed or superseded restart);
// their hub must not keep running.
func TestServer_Stop_NeverStarted_StopsWebSocketHub(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	require.NoError(t, server.Stop())

	returned := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.websocket.GeneralWebSocket(w, r)
		returned <- struct{}{}
	}))
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("a stopped server's hub still accepted a WebSocket client")
	}
}
