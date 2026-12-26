package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouter_WebSocketUpgradeIsRecordedWithoutDuration(t *testing.T) {
	for _, path := range []string{"/api/v1/ws", "/api/v1/ws/scans", "/api/v1/ws/logs"} {
		t.Run(path, func(t *testing.T) {
			rt := newRouterUnderTest(t)
			before := readHTTPMetrics(t, rt.server, path)

			conn, resp, err := websocket.DefaultDialer.Dial(
				"ws"+strings.TrimPrefix(rt.http.URL, "http")+path, http.Header{"Origin": {rt.http.URL}})
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.NoError(t, conn.Close())
			rt.wait(t)

			after := readHTTPMetrics(t, rt.server, path)
			assert.Equal(t, map[string]float64{"101": 1}, added(before.requests, after.requests))
			assert.Empty(t, added(before.durations, after.durations))
			assert.Empty(t, added(before.errors, after.errors))

			records := rt.logged(t, "HTTP request")
			require.Len(t, records, 1)
			assert.EqualValues(t, http.StatusSwitchingProtocols, records[0]["status"])
		})
	}
}

func TestRouter_RefusedWebSocketUpgradeIsAnOrdinaryRequest(t *testing.T) {
	const path = "/api/v1/ws"
	tests := []struct {
		name   string
		header http.Header
		status string
	}{
		{name: "not an upgrade", status: "400"},
		{
			name: "foreign origin",
			header: http.Header{
				"Connection":            {"Upgrade"},
				"Upgrade":               {"websocket"},
				"Sec-Websocket-Version": {"13"},
				"Sec-Websocket-Key":     {"dGhlIHNhbXBsZSBub25jZQ=="},
				"Origin":                {"http://other.example"},
			},
			status: "403",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := newRouterUnderTest(t)
			before := readHTTPMetrics(t, rt.server, path)

			req, err := http.NewRequest(http.MethodGet, rt.http.URL+path, http.NoBody)
			require.NoError(t, err)
			req.Header = tt.header.Clone()
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			rt.wait(t)

			assert.Equal(t, tt.status, jsonNumber(resp.StatusCode))
			after := readHTTPMetrics(t, rt.server, path)
			assert.Equal(t, map[string]float64{tt.status: 1}, added(before.requests, after.requests))
			assert.Equal(t, map[string]float64{"GET": 1}, added(before.durations, after.durations))
		})
	}
}
