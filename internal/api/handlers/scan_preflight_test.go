package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// ── ScanHandler: CreateScan profile pre-flight ────────────────────────────────

func TestScanHandler_CreateScan_ProfilePreflight(t *testing.T) {
	// Profile existence checking moved into ScanService.CreateScan.
	// The handler mock now receives a single CreateScan call whose return value
	// controls the HTTP response; GetProfile is no longer called at the handler layer.

	t.Run("returns 404 when profile_id not found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(nil, errors.NewScanError(errors.CodeNotFound, `profile "no-such-profile" not found`))

		body := `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect","ports":"80","profile_id":"no-such-profile"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Contains(t, resp["message"], "no-such-profile")
	})

	t.Run("returns 500 when profile lookup fails with unexpected error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(nil, fmt.Errorf("connection reset"))

		body := `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect","ports":"80","profile_id":"bad-profile"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("skips profile check when profile_id is empty string", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(makeScan(id, "S", "pending", "connect"), nil)

		body := `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect","ports":"80","profile_id":""}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("skips profile check when profile_id is absent", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(makeScan(id, "S", "pending", "connect"), nil)

		body := `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect","ports":"80"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("proceeds and creates when profile_id exists", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		profileID := "web-scan"
		scanID := uuid.New()
		// Service handles profile existence check internally; handler only sees CreateScan.
		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(makeScan(scanID, "S", "pending", "connect"), nil)

		body := fmt.Sprintf(
			`{"name":"S","targets":["10.0.0.1"],"scan_type":"connect","ports":"80","profile_id":%q}`, profileID)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})
}

// ── ScanHandler: GetScanResults scan pre-flight ───────────────────────────────

func TestScanHandler_GetScanResults_Preflight(t *testing.T) {
	t.Run("returns 404 when scan not found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(nil, errors.ErrNotFoundWithID("scan", scanID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 when scan lookup fails with unexpected error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(nil, fmt.Errorf("database unavailable"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 404 when GetScanResults itself returns not-found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "T", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 0, 50, "").
			Return(nil, int64(0), errors.ErrNotFoundWithID("scan", scanID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// ── validateScanRequest: new rules ───────────────────────────────────────────

func TestValidateScanRequest_NewRules(t *testing.T) {
	h := &ScanHandler{}

	t.Run("ports is required", func(t *testing.T) {
		req := &ScanRequest{Name: "S", Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: ""}
		err := h.validateScanRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ports is required")
	})

	t.Run("too many targets rejected", func(t *testing.T) {
		targets := make([]string, services.MaxTargetCount+1)
		for i := range targets {
			targets[i] = "10.0.0.1"
		}
		req := &ScanRequest{Name: "S", Targets: targets, ScanType: "connect", Ports: "80"}
		err := h.validateScanRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "too many targets")
	})

	t.Run("exactly services.MaxTargetCount targets accepted", func(t *testing.T) {
		targets := make([]string, services.MaxTargetCount)
		for i := range targets {
			targets[i] = "10.0.0.1"
		}
		req := &ScanRequest{Name: "S", Targets: targets, ScanType: "connect", Ports: "80"}
		assert.NoError(t, h.validateScanRequest(req))
	})
}

// ── parsePortToken / parsePortRange edge cases ────────────────────────────────

func TestParsePortSpec_EdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		ports     string
		wantError bool
		errSubstr string
	}{
		// Valid cases
		{"single port", "80", false, ""},
		{"multiple ports", "22,80,443", false, ""},
		{"valid range", "1024-9999", false, ""},
		{"T: prefix single", "T:80", false, ""},
		{"U: prefix single", "U:53", false, ""},
		{"T: prefix range", "T:1024-2048", false, ""},
		{"U: prefix range", "U:1-1024", false, ""},
		{"mixed prefixes", "T:80,U:53,443", false, ""},
		{"port 1 (min)", "1", false, ""},
		{"port 65535 (max)", "65535", false, ""},
		{"range 1-65535 (full)", "1-65535", false, ""},
		{"comma with empty token", "80,,443", true, "port list entry 2 is empty"},
		{"trailing comma", "80,443,", false, ""},
		{"leading/trailing spaces in token", " 80 ", false, ""},

		// Invalid cases — inverted range
		{"inverted range", "9000-1", true, "start must be <= end"},
		{"inverted range 443-80", "443-80", true, "start must be <= end"},

		// Invalid cases — whitespace inside token
		{"spaces in range", "80 - 443", true, "whitespace not allowed"},
		{"tab in port", "80\t443", true, "whitespace not allowed"},

		// Invalid cases — out of range
		{"port 0", "0", true, "must be between 1 and 65535"},
		{"port 65536", "65536", true, "must be between 1 and 65535"},
		{"range start 0", "0-80", true, "must be between 1 and 65535"},
		{"range end 65536", "80-65536", true, "must be between 1 and 65535"},
		{"range start 0 inverted", "0-0", true, "must be between 1 and 65535"},

		// Invalid cases — non-numeric
		{"alpha port", "http", true, "must be a number"},
		{"alpha range start", "http-443", true, "must be a number"},
		{"alpha range end", "80-https", true, "must be a number"},
		{"T: with alpha", "T:http", true, "must be a number"},
		{"U: with alpha range", "U:53-dns", true, "must be a number"},

		// Equal range boundary (start == end) — valid
		{"equal range", "80-80", false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := services.ParsePortSpec(tt.ports)
			if tt.wantError {
				require.Error(t, err, "expected error for ports=%q", tt.ports)
				if tt.errSubstr != "" {
					assert.Contains(t, err.Error(), tt.errSubstr)
				}
			} else {
				assert.NoError(t, err, "expected no error for ports=%q", tt.ports)
			}
		})
	}
}

// ── ScanHandler: GetScanResults mock store — MockScanServicer ────────────────────

func TestScanHandler_GetScanResults_MockStore(t *testing.T) {
	t.Run("returns 200 with empty results and zero summary on GetScanSummary failure", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "T", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 0, 50, "").
			Return([]*db.ScanResult{}, int64(0), nil)
		store.EXPECT().
			GetScanSummary(gomock.Any(), scanID).
			Return(nil, fmt.Errorf("summary unavailable"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Summary failure is treated as a warning; response still 200.
		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, float64(0), resp["total_hosts"])
	})

	t.Run("reports the full result count and the page's position", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		ms := 1200
		page := []*db.ScanResult{
			{ID: uuid.New(), ScanID: scanID, ScanDurationMs: &ms, Port: 22, Protocol: "tcp", State: "open"},
			{ID: uuid.New(), ScanID: scanID, Port: 80, Protocol: "tcp", State: "open"},
		}
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "T", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 2, 2, "").
			Return(page, int64(5), nil)
		store.EXPECT().
			GetScanSummary(gomock.Any(), scanID).
			Return(&db.ScanSummary{
				ScanID: scanID, TotalHosts: 1, TotalPorts: 5, OpenPorts: 2, ClosedPorts: 1, FilteredPorts: 2,
				Duration: 57,
			}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/scans/%s/results?page=2&page_size=2", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, float64(5), resp["total_ports"])
		require.Len(t, resp["results"], 2)
		rows := resp["results"].([]any)
		assert.Equal(t, float64(ms), rows[0].(map[string]any)["scan_duration_ms"])
		assert.NotContains(t, rows[1].(map[string]any), "scan_duration_ms")
		pagination, ok := resp["pagination"].(map[string]any)
		require.True(t, ok, "pagination object missing: %v", resp)
		assert.Equal(t, float64(2), pagination["page"])
		assert.Equal(t, float64(2), pagination["page_size"])
		assert.Equal(t, float64(5), pagination["total_items"])
		assert.Equal(t, float64(3), pagination["total_pages"])
		summary, ok := resp["summary"].(map[string]any)
		require.True(t, ok, "summary object missing: %v", resp)
		assert.Equal(t, float64(2), summary["open_ports"])
		assert.Equal(t, float64(57), summary["duration_ms"])
		assert.Equal(t, float64(1), summary["closed_ports"])
		assert.Equal(t, float64(2), summary["filtered_ports"])
	})

	t.Run("returns 400 for a negative page", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/scans/%s/results?page=-1", uuid.New()), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "must not be negative")
	})

	t.Run("returns 400 for a non-numeric page", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/scans/%s/results?page=abc", uuid.New()), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 when GetScanResults fails", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "T", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 0, 50, "").
			Return(nil, int64(0), fmt.Errorf("db down"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// ── MockScanServicer satisfies ScanServicer interface (compile-time check) ──────────

var _ ScanServicer = (*mocks.MockScanServicer)(nil)
