package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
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
		{"IPv6 above /112", []string{"2001:db8::/111"}, "IPv6 targets are not supported"},
		{"IPv6 /64", []string{"2001:db8::/64"}, "IPv6 targets are not supported"},
		{"octet range like a /8", []string{"10.0-255.0-255.0-255"}, "too large"},
		{"octet range out of bounds", []string{"192.0.2.0-300"}, "not a valid IP address, octet range"},
		{"two IPv4 /16s", []string{"10.0.0.0/16", "10.1.0.0/16"}, "in total"},
		{"two IPv6 /112s", []string{"2001:db8::/112", "2001:db8:1::/112"}, "IPv6 targets are not supported"},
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
	} {
		req := &ScanRequest{Name: "ok", Targets: targets, ScanType: "connect", Ports: "22"}
		assert.NoError(t, handler.validateScanRequest(req), "targets %v", targets)
	}
}

// mockUpdateScanServicer is a ScanServicer that delegates only UpdateScan.
type mockUpdateScanServicer struct {
	nilScanServicer
	updateScanFn func(ctx context.Context, id uuid.UUID, input db.UpdateScanInput) (*db.Scan, error)
}

func (m *mockUpdateScanServicer) UpdateScan(
	ctx context.Context, id uuid.UUID, input db.UpdateScanInput,
) (*db.Scan, error) {
	return m.updateScanFn(ctx, id, input)
}

func putScan(t *testing.T, svc ScanServicer, id string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	handler := NewScanHandler(svc, createTestLogger(), metrics.NewRegistry())
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/scans/"+id, bytes.NewReader(raw))
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	handler.UpdateScan(w, req)
	return w
}

func TestScanHandler_UpdateScan_RejectsInvalidFields(t *testing.T) {
	tests := []struct {
		name    string
		body    map[string]any
		wantMsg string
	}{
		{"ports with nmap flag", map[string]any{"ports": "22 --script=x"}, "whitespace not allowed"},
		{"ports out of range", map[string]any{"ports": "0-99999"}, "between 1 and 65535"},
		{"ports not a number", map[string]any{"ports": "ssh"}, "must be a number"},
		{"unknown scan type", map[string]any{"scan_type": "stealth"}, "invalid scan type"},
		{"name too long", map[string]any{"name": strings.Repeat("a", services.MaxScanNameLength+1)}, "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// nilScanServicer panics if called: validation must stop the request first.
			w := putScan(t, nilScanServicer{}, uuid.NewString(), tt.body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestScanHandler_UpdateScan_ValidFieldsReachService(t *testing.T) {
	id := uuid.New()
	var got db.UpdateScanInput
	svc := &mockUpdateScanServicer{
		updateScanFn: func(_ context.Context, gotID uuid.UUID, input db.UpdateScanInput) (*db.Scan, error) {
			assert.Equal(t, id, gotID)
			got = input
			return &db.Scan{ID: id, Name: "renamed", ScanType: "syn", Ports: "T:22,U:53,8000-8100"}, nil
		},
	}

	w := putScan(t, svc, id.String(), map[string]any{
		"name": "renamed", "scan_type": "syn", "ports": "T:22,U:53,8000-8100",
	})

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "T:22,U:53,8000-8100", raw["ports"])
	require.NotNil(t, got.Ports)
	assert.Equal(t, "T:22,U:53,8000-8100", *got.Ports)
	require.NotNil(t, got.ScanType)
	assert.Equal(t, "syn", *got.ScanType)
}

func TestScanHandler_UpdateScan_WithoutPortsReachesService(t *testing.T) {
	var got db.UpdateScanInput
	svc := &mockUpdateScanServicer{
		updateScanFn: func(_ context.Context, id uuid.UUID, input db.UpdateScanInput) (*db.Scan, error) {
			got = input
			return &db.Scan{ID: id, Name: "renamed", ScanType: "connect", Ports: "22"}, nil
		},
	}

	w := putScan(t, svc, uuid.NewString(), map[string]any{"name": "renamed"})

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "renamed", raw["name"])
	require.NotNil(t, got.Name)
	assert.Equal(t, "renamed", *got.Name)
	assert.Nil(t, got.Ports)
}

func TestScanHandler_UpdateScan_ServiceValidationIs400(t *testing.T) {
	svc := &mockUpdateScanServicer{
		updateScanFn: func(_ context.Context, _ uuid.UUID, _ db.UpdateScanInput) (*db.Scan, error) {
			return nil, apierrors.NewScanError(apierrors.CodeValidation, "invalid port 0")
		},
	}

	w := putScan(t, svc, uuid.NewString(), map[string]any{"ports": "22"})

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, decodeErrorBody(t, w), "invalid port 0")
}

func TestScanHandler_UpdateScan_NotFound(t *testing.T) {
	svc := &mockUpdateScanServicer{
		updateScanFn: func(_ context.Context, _ uuid.UUID, _ db.UpdateScanInput) (*db.Scan, error) {
			return nil, apierrors.ErrNotFound("scan")
		},
	}

	w := putScan(t, svc, uuid.NewString(), map[string]any{"ports": "22"})

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestScanHandler_UpdateScan_State checks how an update's outcome is answered
// and what the handler tells the repository about the request.
func TestScanHandler_UpdateScan_State(t *testing.T) {
	id := uuid.New()
	ports := "80"
	tests := []struct {
		name string
		body map[string]any
		err  error
		// sent is what reaches the repository to compare with the stored scan.
		sent   db.UpdateScanInput
		status int
	}{
		{"name only", map[string]any{"name": "renamed"}, nil, db.UpdateScanInput{}, http.StatusOK},
		{"empty values are not sent on", map[string]any{"ports": "", "scan_type": "", "profile_id": ""},
			nil, db.UpdateScanInput{}, http.StatusOK},
		{"targets", map[string]any{"targets": []string{"192.0.2.1"}}, nil,
			db.UpdateScanInput{Targets: []string{"192.0.2.1"}}, http.StatusOK},
		{"options", map[string]any{"options": map[string]string{"a": "b"}}, nil,
			db.UpdateScanInput{Options: map[string]string{"a": "b"}}, http.StatusOK},
		{"os detection", map[string]any{"os_detection": false}, nil,
			db.UpdateScanInput{OSDetection: new(bool)}, http.StatusOK},
		{"started scan", map[string]any{"ports": "80"},
			apierrors.NewScanError(apierrors.CodeConflict, `scan is in state "completed"`),
			db.UpdateScanInput{Ports: &ports}, http.StatusConflict},
		{"repository failure", map[string]any{"ports": "80"},
			fmt.Errorf("connection reset"),
			db.UpdateScanInput{Ports: &ports}, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got db.UpdateScanInput
			svc := &mockUpdateScanServicer{
				updateScanFn: func(_ context.Context, _ uuid.UUID, input db.UpdateScanInput) (*db.Scan, error) {
					got = input
					if tt.err != nil {
						return nil, tt.err
					}
					return &db.Scan{ID: id, Name: "renamed", ScanType: "connect", Status: "pending"}, nil
				},
			}

			w := putScan(t, svc, id.String(), tt.body)

			require.Equal(t, tt.status, w.Code, w.Body.String())
			assert.Equal(t, tt.sent.Targets, got.Targets)
			assert.Equal(t, tt.sent.Options, got.Options)
			assert.Equal(t, tt.sent.OSDetection, got.OSDetection)
			assert.Equal(t, tt.sent.Ports, got.Ports)
			assert.Nil(t, got.ScanType)
			assert.Nil(t, got.ProfileID)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			switch tt.status {
			case http.StatusOK:
				assert.Equal(t, "connect", raw["scan_type"])
			case http.StatusConflict:
				assert.Equal(t, `scan is in state "completed"`, raw["message"])
			default:
				assert.Contains(t, raw["message"], "failed to update scan")
			}
		})
	}
}

func TestScanWritesRejectIPv6(t *testing.T) {
	h := NewScanHandler(nilScanServicer{}, createTestLogger(), metrics.NewRegistry())
	router := mux.NewRouter()
	router.HandleFunc("/scans", h.CreateScan)
	router.HandleFunc("/scans/{id}", h.UpdateScan).Methods(http.MethodPut)
	router.HandleFunc("/scans/import", h.ImportScan).Methods(http.MethodPost)
	for _, target := range []string{"2001:db8::1", "[2001:db8::1]", "2001:db8::/120", "::ffff:192.0.2.1"} {
		for _, targets := range [][]string{{target}, {"192.0.2.1", target}} {
			for _, route := range []struct{ method, path string }{
				{http.MethodPost, "/scans"},
				{http.MethodPut, "/scans/" + uuid.NewString()},
				{http.MethodPost, "/scans/import"},
			} {
				body := map[string]any{"name": "test", "targets": targets, "scan_type": "connect", "ports": "22"}
				if route.path == "/scans/import" {
					body["nmap_xml"] = "<nmaprun/>"
				}
				raw, err := json.Marshal(body)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(route.method, route.path, bytes.NewReader(raw)))
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Equal(t, fmt.Sprintf("IPv6 targets are not supported: %q", target), decodeErrorBody(t, w))
			}
		}
	}
}
