package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wsShutdownWait = 5 * time.Second

// wsTestServer serves fn and reports on returned each time a handler call ends.
func wsTestServer(t *testing.T, fn http.HandlerFunc) (wsURL string, returned <-chan struct{}) {
	t.Helper()
	done := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn(w, r)
		done <- struct{}{}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http"), done
}

func requireHandlerReturns(t *testing.T, returned <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-returned:
	case <-time.After(wsShutdownWait):
		t.Fatal(msg)
	}
}

func TestWebSocketHandler_Shutdown_IsIdempotent(t *testing.T) {
	handler := NewWebSocketHandler(createTestLogger(), nil)

	assert.NotPanics(t, func() {
		handler.Shutdown()
		handler.Shutdown()
	})
}

// After Shutdown nothing receives on the unregister channel. A connection
// that ends afterwards must still be released, not block its goroutine.
func TestWebSocketHandler_Shutdown_ReleasesConnectedClients(t *testing.T) {
	handler := NewWebSocketHandler(createTestLogger(), nil)
	wsURL, returned := wsTestServer(t, handler.ScanWebSocket)

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	require.Eventually(t, func() bool {
		return handler.GetConnectedClients()[wsConnTypeScan] == 1
	}, wsShutdownWait, 10*time.Millisecond, "client should be registered")

	handler.Shutdown()

	requireHandlerReturns(t, returned, "connection handler still blocked after Shutdown")
	assert.Equal(t, 0, handler.GetConnectedClients()[responseKeyTotal])

	_, _, readErr := conn.ReadMessage()
	assert.Error(t, readErr, "client connection should be closed by the server")
}

func TestWebSocketHandler_Shutdown_RejectsNewConnections(t *testing.T) {
	handler := NewWebSocketHandler(createTestLogger(), nil)
	wsURL, returned := wsTestServer(t, handler.GeneralWebSocket)
	handler.Shutdown()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	requireHandlerReturns(t, returned, "connection handler should return at once after Shutdown")

	_, _, readErr := conn.ReadMessage()
	assert.Error(t, readErr, "a connection made after Shutdown should be closed")
	assert.Equal(t, 0, handler.GetConnectedClients()[responseKeyTotal])
}

func TestWebSocketHandler_Shutdown_EndsLogStreams(t *testing.T) {
	handler := NewWebSocketHandler(createTestLogger(), nil)
	wsURL, returned := wsTestServer(t, handler.LogsWebSocket)

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	handler.Shutdown()

	requireHandlerReturns(t, returned, "log stream should end on Shutdown")

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(wsShutdownWait)))
	_, _, readErr := conn.ReadMessage()
	assert.Error(t, readErr, "log stream connection should be closed")
}

// Close used to replace the client maps while the hub goroutine read them.
// Run under -race.
func TestWebSocketHandler_Shutdown_DoesNotRaceWithBroadcasts(t *testing.T) {
	const rounds, broadcasts = 100, 50
	for range rounds {
		handler := NewWebSocketHandler(createTestLogger(), nil)
		for range broadcasts {
			_ = handler.BroadcastScanUpdate(&ScanUpdateMessage{})
		}
		require.NoError(t, handler.Close())
		handler.Shutdown()
	}
}

// A connection that registers in the same instant as Shutdown must still be
// closed: none may be left in the hub with its handler blocked.
func TestWebSocketHandler_Shutdown_LeavesNoConnectionBehind(t *testing.T) {
	const rounds, dials = 40, 8
	for range rounds {
		handler := NewWebSocketHandler(createTestLogger(), nil)
		returned := make(chan struct{}, dials)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler.ScanWebSocket(w, r)
			returned <- struct{}{}
		}))
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var dialed sync.WaitGroup
		conns := make(chan *websocket.Conn, dials)
		for range dials {
			dialed.Add(1)
			go func() {
				defer dialed.Done()
				if conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil {
					conns <- conn
				}
			}()
		}
		handler.Shutdown()
		dialed.Wait()
		close(conns)

		var opened []*websocket.Conn
		for conn := range conns {
			opened = append(opened, conn)
		}
		for range opened {
			requireHandlerReturns(t, returned, "a connection handler outlived Shutdown")
		}
		assert.Equal(t, 0, handler.GetConnectedClients()[responseKeyTotal])
		for _, conn := range opened {
			_ = conn.Close()
		}
		server.Close()
	}
}

func TestWebSocketHandler_BroadcastAfterShutdown_IsDroppedQuietly(t *testing.T) {
	handler := NewWebSocketHandler(createTestLogger(), nil)
	handler.Shutdown()

	// More than the channel buffer: a stopped hub must not report back-pressure.
	for range bufferSize + 10 {
		require.NoError(t, handler.BroadcastScanUpdate(&ScanUpdateMessage{}))
	}
	require.NoError(t, handler.BroadcastSystemMessage("info", "stopped"))
}
