package handlers

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadPump_CloseCodeLogging checks that a client closing its connection is
// not logged as an error, while other close codes still are (#1760).
func TestReadPump_CloseCodeLogging(t *testing.T) {
	frame := func(code int) []byte { return websocket.FormatCloseMessage(code, "") }
	cases := []struct {
		name    string
		payload []byte // of the close frame the client sends; empty has no code
		drop    bool   // drop the connection without a close frame
		logged  bool
	}{
		{name: "normal closure", payload: frame(websocket.CloseNormalClosure)},
		{name: "going away", payload: frame(websocket.CloseGoingAway)},
		{name: "no status"},
		{name: "dropped without a close frame", drop: true},
		{name: "policy violation", payload: frame(websocket.ClosePolicyViolation), logged: true},
		{name: "internal error", payload: frame(websocket.CloseInternalServerErr), logged: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			handler := NewWebSocketHandler(slog.New(slog.NewTextHandler(&log, nil)), nil)
			t.Cleanup(handler.Shutdown)

			// done closes once readPump has returned, after its logging.
			done := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if !assert.NoError(t, err) {
					return
				}
				defer func() { _ = conn.Close() }()
				handler.readPump(conn, "test")
			}))
			t.Cleanup(server.Close)

			client, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			require.NoError(t, response.Body.Close())
			if tc.drop {
				require.NoError(t, client.UnderlyingConn().Close())
			} else {
				require.NoError(t, client.WriteControl(websocket.CloseMessage, tc.payload, time.Now().Add(time.Second)))
			}

			select {
			case <-done:
			case <-time.After(5 * time.Second):
				require.Fail(t, "readPump did not return")
			}
			assert.Equal(t, tc.logged, strings.Contains(log.String(), "level=ERROR"), "log: %s", log.String())
		})
	}
}
