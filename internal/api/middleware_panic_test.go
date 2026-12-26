package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// routerUnderTest serves a real router over a connection and keeps what it logs.
type routerUnderTest struct {
	server *Server
	http   *httptest.Server
	log    bytes.Buffer
	done   chan struct{}
}

func newRouterUnderTest(t *testing.T) *routerUnderTest {
	t.Helper()
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, server.Stop()) })

	rt := &routerUnderTest{server: server, done: make(chan struct{}, 1)}
	server.logger = slog.New(slog.NewJSONHandler(&rt.log, nil))
	rt.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Deferred: an aborted request ends in a panic. A hijacked request
		// is not waited for by Close.
		defer func() { rt.done <- struct{}{} }()
		server.router.ServeHTTP(w, r)
	}))
	t.Cleanup(rt.http.Close)
	return rt
}

// get requests path and waits until the server has finished with the request.
// The error is the client's: no response, or one cut short.
func (rt *routerUnderTest) get(t *testing.T, path string) (status int, body string, err error) {
	t.Helper()
	// Keep-alives off: the client retries a request on a reused connection.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get(rt.http.URL + path)
	if err == nil {
		status = resp.StatusCode
		var raw []byte
		raw, err = io.ReadAll(resp.Body)
		body = string(raw)
		_ = resp.Body.Close()
	}
	rt.wait(t)
	return status, body, err
}

func (rt *routerUnderTest) wait(t *testing.T) {
	t.Helper()
	select {
	case <-rt.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not finish the request")
	}
}

// logged returns the log records with the given message.
func (rt *routerUnderTest) logged(t *testing.T, msg string) []map[string]any {
	t.Helper()
	records := make([]map[string]any, 0)
	for _, line := range strings.Split(strings.TrimSpace(rt.log.String()), "\n") {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record["msg"] == msg {
			records = append(records, record)
		}
	}
	return records
}

// httpSeries reads the series of an API metric for one path, keyed by the
// value of byLabel: a counter's value, or a histogram's sample count. The
// registry is global, so tests compare before and after.
func httpSeries(t *testing.T, server *Server, metric, path, byLabel string) map[string]float64 {
	t.Helper()
	families, err := server.prom.GetRegistry().Gather()
	require.NoError(t, err)
	series := make(map[string]float64)
	for _, family := range families {
		if family.GetName() != metric {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := make(map[string]string)
			for _, pair := range m.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}
			if labels["path"] == path {
				series[labels[byLabel]] += m.GetCounter().GetValue() +
					float64(m.GetHistogram().GetSampleCount())
			}
		}
	}
	return series
}

type httpMetrics struct {
	requests, errors, durations map[string]float64
}

func readHTTPMetrics(t *testing.T, server *Server, path string) httpMetrics {
	t.Helper()
	return httpMetrics{
		requests:  httpSeries(t, server, "scanorama_api_requests_total", path, "status"),
		errors:    httpSeries(t, server, "scanorama_api_errors_total", path, "error_type"),
		durations: httpSeries(t, server, "scanorama_api_request_duration_seconds", path, "method"),
	}
}

// added returns the series that grew since before, with the growth.
func added(before, after map[string]float64) map[string]float64 {
	diff := make(map[string]float64)
	for key, value := range after {
		if d := value - before[key]; d != 0 {
			diff[key] = d
		}
	}
	return diff
}

func TestRouter_PanickingRequestIsRecorded(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		// What the client gets. clientStatus 0 means no response.
		clientStatus int
		clientCut    bool
		body         string
		// What is recorded.
		status    string
		errorType string
		panicLogs int
	}{
		{
			name:         "panic before the response",
			handler:      func(http.ResponseWriter, *http.Request) { panic("boom") },
			clientStatus: http.StatusInternalServerError,
			body:         "internal server error",
			status:       "500",
			errorType:    "server_error",
			panicLogs:    1,
		},
		{
			name: "panic after setting headers for a body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "0")
				w.Header().Set("Content-Encoding", "gzip")
				panic("boom")
			},
			clientStatus: http.StatusInternalServerError,
			body:         "internal server error",
			status:       "500",
			errorType:    "server_error",
			panicLogs:    1,
		},
		{
			name: "panic after part of an error response",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("partial"))
				panic("boom")
			},
			clientStatus: http.StatusServiceUnavailable,
			clientCut:    true,
			body:         "partial",
			status:       "503",
			errorType:    "aborted",
			panicLogs:    1,
		},
		{
			name: "panic after part of the body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("partial"))
				panic("boom")
			},
			clientStatus: http.StatusOK,
			clientCut:    true,
			body:         "partial",
			status:       "200",
			errorType:    "aborted",
			panicLogs:    1,
		},
		{
			name: "panic after the status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				panic("boom")
			},
			clientStatus: http.StatusAccepted,
			clientCut:    true,
			status:       "202",
			errorType:    "aborted",
			panicLogs:    1,
		},
		{
			name: "panic after a flush through ResponseController",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_ = http.NewResponseController(w).Flush()
				panic("boom")
			},
			clientStatus: http.StatusOK,
			clientCut:    true,
			status:       "200",
			errorType:    "aborted",
			panicLogs:    1,
		},
		{
			name: "panic after an informational status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusEarlyHints)
				panic("boom")
			},
			clientStatus: http.StatusInternalServerError,
			body:         "internal server error",
			status:       "500",
			errorType:    "server_error",
			panicLogs:    1,
		},
		{
			name:      "abort before the response",
			handler:   func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
			clientCut: true,
			status:    "0",
			errorType: "aborted",
		},
		{
			name: "abort after part of the body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("partial"))
				panic(http.ErrAbortHandler)
			},
			clientStatus: http.StatusOK,
			clientCut:    true,
			body:         "partial",
			status:       "200",
			errorType:    "aborted",
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := newRouterUnderTest(t)
			path := "/test/panic/" + string(rune('a'+i))
			rt.server.router.Handle(path, tt.handler)
			before := readHTTPMetrics(t, rt.server, path)

			status, body, err := rt.get(t, path)

			assert.Equal(t, tt.clientStatus, status)
			assert.Equal(t, tt.clientCut, err != nil, "client error: %v", err)
			assert.Contains(t, body, tt.body)

			after := readHTTPMetrics(t, rt.server, path)
			assert.Equal(t, map[string]float64{tt.status: 1}, added(before.requests, after.requests))
			assert.Equal(t, map[string]float64{tt.errorType: 1}, added(before.errors, after.errors))
			assert.Equal(t, map[string]float64{"GET": 1}, added(before.durations, after.durations))

			records := rt.logged(t, "HTTP request")
			require.Len(t, records, 1)
			assert.Equal(t, tt.status, jsonNumber(records[0]["status"]))
			assert.Len(t, rt.logged(t, "Panic in API handler"), tt.panicLogs)
		})
	}
}

func jsonNumber(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestRouter_PanicAfterHijackWritesNothing(t *testing.T) {
	rt := newRouterUnderTest(t)
	const path = "/test/panic/hijacked"
	rt.server.router.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n"))
		panic("boom")
	})
	before := readHTTPMetrics(t, rt.server, path)

	status, _, err := rt.get(t, path)

	require.NoError(t, err)
	assert.Equal(t, http.StatusSwitchingProtocols, status)
	after := readHTTPMetrics(t, rt.server, path)
	assert.Equal(t, map[string]float64{"101": 1}, added(before.requests, after.requests))
	assert.Len(t, rt.logged(t, "HTTP request"), 1)
	assert.Len(t, rt.logged(t, "Panic in API handler"), 1)
	// Recovery must not try to answer on the handler's connection.
	assert.Empty(t, rt.logged(t, "API error"))
}
