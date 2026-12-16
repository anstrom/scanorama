package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/metrics"
)

// decodeErrorBody asserts a JSON error response and returns its "message".
func decodeErrorBody(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, http.StatusText(w.Code), raw["error"])
	msg, ok := raw["message"].(string)
	require.True(t, ok, "message key missing: %v", raw)
	return msg
}

func TestScanHandler_CreateScan_TargetSize(t *testing.T) {
	tests := []struct {
		name    string
		targets []string
		wantMsg string
	}{
		{"IPv4 whole internet", []string{"0.0.0.0/0"}, "too large"},
		{"IPv4 /8", []string{"10.0.0.0/8"}, "too large"},
		{"IPv4 above /16", []string{"10.0.0.0/15"}, "too large"},
		{"IPv6 above /112", []string{"fd00::/111"}, "too large"},
		{"IPv6 /64", []string{"fd00::/64"}, "too large"},
		{"two IPv4 /16s", []string{"10.0.0.0/16", "10.1.0.0/16"}, "in total"},
		{"two IPv6 /112s", []string{"fd00::/112", "fd00:1::/112"}, "in total"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// nilScanServicer panics if called: validation must stop the request first.
			handler := NewScanHandler(nilScanServicer{}, createTestLogger(), metrics.NewRegistry())
			body, err := json.Marshal(ScanRequest{
				Name: "big", Targets: tt.targets, ScanType: "connect", Ports: "22",
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewReader(body))
			w := httptest.NewRecorder()

			handler.CreateScan(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestScanHandler_ValidateScanRequest_TargetSizeAtLimit(t *testing.T) {
	handler := NewScanHandler(nilScanServicer{}, createTestLogger(), metrics.NewRegistry())
	for _, targets := range [][]string{
		{"10.0.0.0/16"},
		{"10.0.0.0/17"},
		{"fd00::/112"},
		{"fd00::/113"},
		{"10.0.0.0/17", "fd00::/113"},
	} {
		req := &ScanRequest{Name: "ok", Targets: targets, ScanType: "connect", Ports: "22"}
		assert.NoError(t, handler.validateScanRequest(req), "targets %v", targets)
	}
}
