package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/metrics"
)

// postCreateHost sends body to CreateHost with a service that must not be
// reached: every case here fails while the body is parsed.
func postCreateHost(t *testing.T, body string) (w *httptest.ResponseRecorder, raw map[string]any) {
	t.Helper()
	handler := NewHostHandler(nilHostServicer{}, createTestLogger(), metrics.NewRegistry())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	handler.CreateHost(w, req)

	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return w, raw
}

func TestCreateHost_TrailingDataAfterJSON(t *testing.T) {
	w, raw := postCreateHost(t, `{"ip_address":"192.0.2.15"} trailing`)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "Bad Request", raw["error"])
	assert.Contains(t, raw["message"], "unexpected data after the JSON value")
}

func TestCreateHost_OversizedBody(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "value over the limit",
			body: `{"hostname":"` + strings.Repeat("a", int(DefaultMaxRequestBodySize)) + `"}`,
		},
		{
			name: "trailing data over the limit",
			body: `{"ip_address":"192.0.2.15"}` + strings.Repeat(" ", int(DefaultMaxRequestBodySize)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, raw := postCreateHost(t, tt.body)

			assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
			assert.Equal(t, "Request Entity Too Large", raw["error"])
			assert.Equal(t, "request body too large (max 10MB)", raw["message"])
		})
	}
}

func TestWriteError_WrappedBodyTooLargeIs413(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tags", http.NoBody)
	w := httptest.NewRecorder()

	writeError(w, req, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", errRequestBodyTooLarge))

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}
