package api

import (
	"encoding/json"
	"net/http"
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
}
