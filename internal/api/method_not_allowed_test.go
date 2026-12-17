package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouter_WrongMethodIs405WithAllow(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	tests := []struct {
		method, path, allow string
	}{
		{http.MethodPatch, "/api/v1/hosts", "DELETE, GET, POST"},
		{http.MethodDelete, "/api/v1/health", "GET"},
		{http.MethodPost, "/api/v1/auth/session", ""}, // POST is allowed: not a 405
		{http.MethodPost, "/metrics", "GET"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := serve(t, server, tt.method, tt.path, nil)
			if tt.allow == "" {
				assert.NotEqual(t, http.StatusMethodNotAllowed, rec.Code)
				return
			}

			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, tt.allow, rec.Header().Get("Allow"))
			assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

			var raw map[string]any
			require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
			assert.Equal(t, "Method Not Allowed", raw["error"])
			assert.Equal(t, "method "+tt.method+" not allowed on "+tt.path, raw["message"])
			assert.NotEmpty(t, raw["request_id"])
			assert.Equal(t, raw["request_id"], rec.Header().Get("X-Request-ID"))
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
		})
	}
}

func TestRouter_WrongMethodOnPathWithVariable(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	rec := serve(t, server, http.MethodPatch, "/api/v1/scans/00000000-0000-0000-0000-000000000001/stop", nil)

	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	assert.Equal(t, "POST", rec.Header().Get("Allow"))
}

func TestRouter_UnknownAPIPathStays404(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	rec := serve(t, server, http.MethodPatch, "/api/v1/no-such-thing", nil)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, rec.Header().Get("Allow"))
	assertJSONNotFound(t, rec, "/api/v1/no-such-thing")
}

// assertJSONNotFound checks a 404 has the API's error shape and a request ID.
func assertJSONNotFound(t *testing.T, rec *httptest.ResponseRecorder, path string) {
	t.Helper()
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.NotEmpty(t, rec.Header().Get("X-Request-ID"))
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
	assert.Equal(t, "Not Found", raw["error"])
	assert.Equal(t, "no API route for "+path, raw["message"])
	assert.Equal(t, rec.Header().Get("X-Request-ID"), raw["request_id"])
}

// A fixed path beside an {id} route is not taken for an ID: a method the
// fixed path does not serve is 405, not a 400 "invalid id".
func TestRouter_FixedPathBesideIDRouteIs405(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	tests := []struct {
		method, path, allow string
	}{
		{http.MethodDelete, "/api/v1/networks/stats", "GET"},
		{http.MethodPut, "/api/v1/networks/stats", "GET"},
		{http.MethodDelete, "/api/v1/scans/export", "GET"},
		{http.MethodPut, "/api/v1/scans/diff", "GET"},
		{http.MethodDelete, "/api/v1/scans/activity", "GET"},
		{http.MethodDelete, "/api/v1/hosts/export", "GET"},
		{http.MethodPut, "/api/v1/hosts/bulk/tags", "POST"},
		{http.MethodGet, "/api/v1/schedules/smart-scan", "POST"},
		{http.MethodDelete, "/api/v1/schedules/smart-scan", "POST"},
		{http.MethodPost, "/api/v1/discovery/compare", "GET"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := serve(t, server, tt.method, tt.path, nil)

			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, tt.allow, rec.Header().Get("Allow"))
			var raw map[string]any
			require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
			assert.Equal(t, "Method Not Allowed", raw["error"])
		})
	}
}

// In a collection with fixed paths, an ID that is not a UUID matches no
// route; a UUID still reaches the {id} routes.
func TestRouter_IDRoutesMatchOnlyUUIDs(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	rec := serve(t, server, http.MethodDelete, "/api/v1/networks/not-a-uuid", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assertJSONNotFound(t, rec, "/api/v1/networks/not-a-uuid")

	rec = serve(t, server, http.MethodPatch, "/api/v1/networks/00000000-0000-0000-0000-000000000001", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	assert.Equal(t, "DELETE, GET, PUT", rec.Header().Get("Allow"))
}
