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

// Behind a proxy that rewrites Host, live updates must work wherever signing
// in works, and a foreign page must get neither.
func TestWebSocket_BehindHostRewritingProxy(t *testing.T) {
	const key = "ws-proxy-test-key"
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{key}
	server, err := New(cfg, nil)
	require.NoError(t, err)
	ts := httptest.NewServer(server.httpServer.Handler)
	t.Cleanup(func() {
		server.closeWebSockets()
		ts.Close()
	})

	const uiOrigin = "https://scanorama.example.com"
	tests := []struct {
		name    string
		headers map[string]string
		allowed bool
	}{
		{"fetch metadata and forwarded host", map[string]string{
			"Origin": uiOrigin, "X-Forwarded-Host": "scanorama.example.com", "Sec-Fetch-Site": "same-origin"}, true},
		{"forwarded host only", map[string]string{
			"Origin": uiOrigin, "X-Forwarded-Host": "scanorama.example.com"}, true},
		{"fetch metadata only", map[string]string{
			"Origin": uiOrigin, "Sec-Fetch-Site": "same-origin"}, true},
		{"no trace of the original host", map[string]string{"Origin": uiOrigin}, false},
		{"foreign page through the proxy", map[string]string{
			"Origin": "https://evil.example", "X-Forwarded-Host": "scanorama.example.com"}, false},
		{"foreign page per fetch metadata", map[string]string{
			"Origin": uiOrigin, "X-Forwarded-Host": "scanorama.example.com", "Sec-Fetch-Site": "cross-site"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Sign-in: past the origin check it answers 503, as there is no database.
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/session",
				strings.NewReader(`{"api_key":"`+key+`"}`))
			require.NoError(t, err)
			header := http.Header{"X-Api-Key": {key}}
			for k, v := range tt.headers {
				req.Header.Set(k, v)
				header.Set(k, v)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tt.allowed, resp.StatusCode != http.StatusForbidden, "sign-in answered %d", resp.StatusCode)

			for _, path := range []string{"/api/v1/ws", "/api/v1/ws/logs"} {
				conn, wsResp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+path, header)
				require.NotNil(t, wsResp, path)
				_ = wsResp.Body.Close() // not the connection: Dial buffers the body
				if !tt.allowed {
					require.Error(t, err, path)
					assert.Equal(t, http.StatusForbidden, wsResp.StatusCode, path)
					continue
				}
				require.NoError(t, err, path)
				assert.NoError(t, conn.Close())
			}
		})
	}
}
