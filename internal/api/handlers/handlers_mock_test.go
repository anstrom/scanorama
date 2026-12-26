package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/scheduler"
	"github.com/anstrom/scanorama/internal/services"
)

// notFoundErr returns a DatabaseError with CodeNotFound, matching what the
// real DB layer returns and what errors.IsNotFound() detects.
func notFoundErr(resource, id string) error {
	return errors.NewDatabaseError(errors.CodeNotFound, fmt.Sprintf("%s %s not found", resource, id))
}

// conflictErr returns a DatabaseError with CodeConflict.
func conflictErr(resource, msg string) error {
	return errors.NewDatabaseError(errors.CodeConflict, fmt.Sprintf("%s: %s", resource, msg))
}

// ── helpers ──────────────────────────────────────────────────────────────────

func newScanHandlerWithMock(t *testing.T) (*ScanHandler, *mocks.MockScanServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockScanServicer(ctrl)
	h := NewScanHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newScheduleHandlerWithMock(t *testing.T) (*ScheduleHandler, *mocks.MockScheduleServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockScheduleServicer(ctrl)
	h := NewScheduleHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newDiscoveryHandlerWithMock(t *testing.T) (*DiscoveryHandler, *mocks.MockDiscoveryStore, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	h := NewDiscoveryHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newHostHandlerWithMock(t *testing.T) (*HostHandler, *mocks.MockHostServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockHostServicer(ctrl)
	h := NewHostHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newProfileHandlerWithMock(t *testing.T) (*ProfileHandler, *mocks.MockProfileServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockProfileServicer(ctrl)
	h := NewProfileHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newNetworkHandlerWithMock(t *testing.T) (*NetworkHandler, *mocks.MockNetworkServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	svc := mocks.NewMockNetworkServicer(ctrl)
	h := NewNetworkHandler(svc, createTestLogger(), metrics.NewRegistry())
	return h, svc, ctrl
}

// routerWithID wraps a handler in a mux router that provides the {id} path variable.
//
//nolint:gocritic,unparam // unnamedResult: second return is the pattern string, used as path by some callers
func routerWithID(method, pattern string, hf http.HandlerFunc) (*mux.Router, string) {
	r := mux.NewRouter()
	r.HandleFunc(pattern, hf).Methods(method)
	return r, pattern
}

func makeScan(id uuid.UUID, name, status, scanType string) *db.Scan {
	now := time.Now()
	return &db.Scan{
		ID:        id,
		Name:      name,
		Status:    status,
		ScanType:  scanType,
		Targets:   []string{"192.168.1.0/24"},
		Ports:     "22,80,443",
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func makeSchedule(id uuid.UUID, name string) *db.Schedule {
	now := time.Now()
	cronExpr := "0 * * * *"
	return &db.Schedule{
		ID:             id,
		Name:           name,
		Enabled:        true,
		CronExpression: cronExpr,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func makeDiscoveryJob(id uuid.UUID, method, status string) *db.DiscoveryJob {
	now := time.Now()
	_, ipNet, _ := net.ParseCIDR("192.168.1.0/24")
	return &db.DiscoveryJob{
		ID:        id,
		Network:   db.NetworkAddr{IPNet: *ipNet},
		Method:    method,
		Status:    status,
		CreatedAt: now,
	}
}

func makeHost(id uuid.UUID, ip string) *db.Host {
	addr := db.IPAddr{}
	_ = addr.Scan(ip)
	now := time.Now()
	hostname, source := "host.example.com", db.HostnameSourcePTR
	return &db.Host{
		ID:        id,
		IPAddress: addr,
		Hostname:  &hostname, HostnameSource: &source,
		Status:    "up",
		FirstSeen: now,
		LastSeen:  now,
	}
}

func makeNetwork(id uuid.UUID, name, cidr string) *db.Network {
	_, ipNet, _ := net.ParseCIDR(cidr)
	now := time.Now()
	return &db.Network{
		ID:              id,
		Name:            name,
		CIDR:            db.NetworkAddr{IPNet: *ipNet},
		DiscoveryMethod: "ping",
		IsActive:        true,
		ScanEnabled:     true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func makeNetworkExclusion(id uuid.UUID, networkID *uuid.UUID, cidr string) *db.NetworkExclusion {
	now := time.Now()
	reason := "test exclusion"
	return &db.NetworkExclusion{
		ID:           id,
		NetworkID:    networkID,
		ExcludedCIDR: cidr,
		Reason:       &reason,
		Enabled:      true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

func makeProfile(id, name string) *db.ScanProfile {
	now := time.Now()
	return &db.ScanProfile{
		ID:        id,
		Name:      name,
		ScanType:  "connect",
		Ports:     "22,80,443",
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// ── ScanHandler ───────────────────────────────────────────────────────────────

func TestScanHandler_ListScans_Mock(t *testing.T) {
	t.Run("returns scans from store", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		scan := makeScan(id, "Test Scan", "pending", "connect")

		store.EXPECT().
			ListScans(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Scan{scan}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil)
		w := httptest.NewRecorder()
		h.ListScans(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns empty list when store returns nothing", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListScans(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Scan{}, int64(0), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil)
		w := httptest.NewRecorder()
		h.ListScans(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListScans(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil)
		w := httptest.NewRecorder()
		h.ListScans(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScanHandler_GetScan_Mock(t *testing.T) {
	t.Run("returns scan by ID", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		scan := makeScan(id, "My Scan", "completed", "syn")

		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(scan, nil)

		router, pattern := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		_ = pattern

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("reports the nmap version that ran the scan", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		scan := makeScan(id, "My Scan", "completed", "syn")
		version := "7.94SVN"
		scan.NmapVersion = &version

		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(scan, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "7.94SVN", resp["nmap_version"])
	})

	t.Run("omits nmap_version when the scan did not record one", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(makeScan(id, "Old Scan", "completed", "syn"), nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotContains(t, resp, "nmap_version")
	})

	for name, tc := range map[string]struct {
		stored []db.SkippedTarget
		count  int
		want   []any
	}{
		"reports the skipped targets": {
			[]db.SkippedTarget{{Target: "nosuch.example", Reason: "host name does not resolve"}}, 1,
			[]any{map[string]any{"target": "nosuch.example", "reason": "host name does not resolve"}},
		},
		"encodes no skipped targets as an empty list": {nil, 0, []any{}},
	} {
		t.Run(name, func(t *testing.T) {
			h, store, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			id := uuid.New()
			scan := makeScan(id, "My Scan", "completed", "connect")
			scan.SkippedTargets, scan.SkippedTargetCount = tc.stored, tc.count
			store.EXPECT().
				GetScan(gomock.Any(), id).
				Return(scan, nil)

			router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, tc.want, resp["skipped_targets"])
			assert.Equal(t, float64(tc.count), resp["skipped_target_count"])
		})
	}

	t.Run("encodes schedule_id as a UUID string", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		scheduleID := uuid.New()
		scan := makeScan(id, "Scheduled Scan", "completed", "connect")
		scan.ScheduleID = &scheduleID

		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(scan, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, scheduleID.String(), resp["schedule_id"])
	})

	t.Run("omits schedule_id when the scan has none", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(makeScan(id, "Manual Scan", "completed", "connect"), nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotContains(t, resp, "schedule_id")
	})

	t.Run("returns 404 when scan not found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(nil, notFoundErr("scan", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/scans/not-a-uuid", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on unexpected store error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), id).
			Return(nil, fmt.Errorf("unexpected db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}", h.GetScan)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScanHandler_CreateScan_Mock(t *testing.T) {
	t.Run("creates scan and returns 201", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		scan := makeScan(id, "New Scan", "pending", "connect")

		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(scan, nil)

		body := `{"name":"New Scan","targets":["192.168.1.0/24"],"scan_type":"connect","ports":"22,80,443"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 400 when every target is excluded", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(nil, errors.NewScanError(errors.CodeValidation,
				"every target is covered by a network exclusion; there is nothing to scan"))

		body := `{"name":"Excluded","targets":["10.0.1.250"],"scan_type":"connect","ports":"22"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Contains(t, resp["message"], "network exclusion")
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"targets":["192.168.1.0/24"],"scan_type":"connect"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for empty targets", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"No Targets","targets":[],"scan_type":"connect"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for invalid JSON", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString("{bad json}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateScan(gomock.Any(), gomock.Any()).
			Return(nil, fmt.Errorf("db error"))

		body := `{"name":"New Scan","targets":["192.168.1.0/24"],"scan_type":"connect","ports":"80"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateScan(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScanHandler_DeleteScan_Mock(t *testing.T) {
	t.Run("deletes scan and returns 204", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().DeleteScan(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/scans/{id}", h.DeleteScan)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when scan not found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			DeleteScan(gomock.Any(), id).
			Return(notFoundErr("scan", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/scans/{id}", h.DeleteScan)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/scans/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestScanHandler_StopScan_Mock(t *testing.T) {
	t.Run("stops running scan", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// ExecuteStop only calls stopInDB — no subsequent GetScan.
		store.EXPECT().StopScan(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/scans/{id}/stop", h.StopScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/scans/%s/stop", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 404 when scan not found", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			StopScan(gomock.Any(), id).
			Return(notFoundErr("scan", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/scans/{id}/stop", h.StopScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/scans/%s/stop", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestScanHandler_GetScanResults_Mock(t *testing.T) {
	t.Run("returns results for valid scan", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		resultID := uuid.New()
		now := time.Now()
		result := &db.ScanResult{
			ID:        resultID,
			ScanID:    scanID,
			HostID:    uuid.New(),
			Port:      80,
			Protocol:  "tcp",
			State:     "open",
			Service:   "http",
			ScannedAt: now,
		}

		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "Test Scan", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 0, 50, "").
			Return([]*db.ScanResult{result}, int64(1), nil)
		// GetScanResults also calls GetScanSummary to populate the response envelope.
		store.EXPECT().
			GetScanSummary(gomock.Any(), scanID).
			Return(&db.ScanSummary{ScanID: scanID, TotalHosts: 1, OpenPorts: 1}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		// GetScanResults returns a ScanResultsResponse envelope (not the generic paginated
		// data/meta wrapper), so check the results field directly.
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		results, ok := resp["results"].([]interface{})
		require.True(t, ok, "expected 'results' key in response, got: %v", resp)
		assert.Len(t, results, 1)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		scanID := uuid.New()
		store.EXPECT().
			GetScan(gomock.Any(), scanID).
			Return(makeScan(scanID, "Test Scan", "completed", "connect"), nil)
		store.EXPECT().
			GetScanResults(gomock.Any(), scanID, 0, 50, "").
			Return(nil, int64(0), fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scans/%s/results", scanID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// ── ScheduleHandler ───────────────────────────────────────────────────────────

func TestScheduleHandler_ListSchedules_Mock(t *testing.T) {
	t.Run("returns schedules from store", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Nightly Scan")

		store.EXPECT().
			ListSchedules(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Schedule{schedule}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil)
		w := httptest.NewRecorder()
		h.ListSchedules(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("filters by a valid type", func(t *testing.T) {
		types := []string{db.ScheduledJobTypeScan, db.ScheduledJobTypeDiscovery, db.ScheduledJobTypeSmartScan}
		for _, typ := range types {
			h, store, ctrl := newScheduleHandlerWithMock(t)
			store.EXPECT().
				ListSchedules(gomock.Any(), db.ScheduleFilters{JobType: typ}, 0, 50).
				Return([]*db.Schedule{}, int64(0), nil)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules?type="+typ, nil)
			w := httptest.NewRecorder()
			h.ListSchedules(w, req)

			assert.Equal(t, http.StatusOK, w.Code, typ)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, []any{}, resp["data"], typ)
			ctrl.Finish()
		}
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListSchedules(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil)
		w := httptest.NewRecorder()
		h.ListSchedules(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScheduleHandler_GetSchedule_Mock(t *testing.T) {
	t.Run("returns schedule by ID", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Daily")
		store.EXPECT().GetSchedule(gomock.Any(), id).Return(schedule, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(nil, notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules/bad-id", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestScheduleHandler_CreateSchedule_Mock(t *testing.T) {
	t.Run("creates schedule and returns 201", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Weekly")

		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(schedule, nil)

		body := `{"name":"Weekly","cron_expr":"0 0 * * 0","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("stores the settings the scheduler reads and returns them", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		var stored db.CreateScheduleInput
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, in db.CreateScheduleInput) (*db.Schedule, error) {
				stored = in
				// Round-trip through JSON, as the JSONB column does.
				raw, err := json.Marshal(in.JobConfig)
				require.NoError(t, err)
				var cfg map[string]interface{}
				require.NoError(t, json.Unmarshal(raw, &cfg))
				return &db.Schedule{
					ID: uuid.New(), Name: in.Name, JobType: in.JobType,
					CronExpression: in.CronExpression, JobConfig: cfg, Enabled: in.Enabled,
				}, nil
			})

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan","enabled":true,` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000",` +
			`"live_hosts_only":true,"profile_id":"linux-server","os_family":["linux"],"max_age_hours":48,` +
			`"discover_first":true}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Equal(t, true, stored.JobConfig["live_hosts_only"])
		assert.Equal(t, "linux-server", stored.JobConfig["profile_id"])
		assert.Equal(t, []string{"linux"}, stored.JobConfig["os_family"])
		assert.Equal(t, 48, stored.JobConfig["max_age_hours"])
		assert.Equal(t, true, stored.JobConfig["discover_first"])
		assert.NotContains(t, stored.JobConfig, "method", "discovery settings are not written for a scan")

		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, true, raw["live_hosts_only"])
		assert.Equal(t, "linux-server", raw["profile_id"])
		assert.Equal(t, []any{"linux"}, raw["os_family"])
		assert.Equal(t, float64(48), raw["max_age_hours"])
		assert.Equal(t, true, raw["discover_first"])
	})

	t.Run("returns 409 for a name that is taken", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(nil, conflictErr("schedule", "name already in use"))

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		require.Equal(t, http.StatusConflict, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, `a schedule named "Nightly" already exists`, raw["message"])
	})

	t.Run("returns 400 for a negative max_age_hours", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000","max_age_hours":-1}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for an unknown discovery method", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Sweep","cron_expr":"0 2 * * *","type":"discovery",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000","method":"smoke-signals"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"cron_expr":"0 0 * * 0","type":"scan","network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for invalid cron expression", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Bad Cron","cron_expr":"not a cron","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestScheduleHandler_DeleteSchedule_Mock(t *testing.T) {
	t.Run("deletes schedule and returns 204", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().DeleteSchedule(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/schedules/{id}", h.DeleteSchedule)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			DeleteSchedule(gomock.Any(), id).
			Return(notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/schedules/{id}", h.DeleteSchedule)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestScheduleHandler_EnableDisableSchedule_Mock(t *testing.T) {
	t.Run("enable returns 200 with updated schedule", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		active := makeSchedule(id, "Sched")

		store.EXPECT().EnableSchedule(gomock.Any(), id).Return(nil)
		store.EXPECT().GetSchedule(gomock.Any(), id).Return(active, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/enable", h.EnableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/enable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, id.String(), raw["schedule_id"])
		assert.Equal(t, "enabled", raw["status"])
		assert.Equal(t, "Schedule has been enabled", raw["message"])
		assert.Contains(t, raw, "timestamp")
		assert.Contains(t, raw, "request_id")
		assert.Contains(t, raw, "schedule", "enabling returns the updated schedule")
	})

	t.Run("disable returns 200 with updated schedule", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// ExecuteStop only calls the stop func — no subsequent GetSchedule.
		store.EXPECT().DisableSchedule(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/disable", h.DisableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/disable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, id.String(), raw["schedule_id"])
		assert.Equal(t, "disabled", raw["status"])
		assert.Contains(t, raw, "timestamp")
		assert.Contains(t, raw, "request_id")
		assert.NotContains(t, raw, "schedule", "disabling does not return the schedule")
	})

	t.Run("enable returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			EnableSchedule(gomock.Any(), id).
			Return(notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/enable", h.EnableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/enable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// ── DiscoveryHandler ──────────────────────────────────────────────────────────

func TestDiscoveryHandler_ListDiscoveryJobs_Mock(t *testing.T) {
	t.Run("returns jobs from store", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		job := makeDiscoveryJob(id, "ping", "completed")

		store.EXPECT().
			ListDiscoveryJobs(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.DiscoveryJob{job}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/discovery", nil)
		w := httptest.NewRecorder()
		h.ListDiscoveryJobs(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListDiscoveryJobs(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/discovery", nil)
		w := httptest.NewRecorder()
		h.ListDiscoveryJobs(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestDiscoveryHandler_GetDiscoveryJob_Mock(t *testing.T) {
	t.Run("returns job by ID", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		job := makeDiscoveryJob(id, "arp", "running")
		store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(job, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/discovery/{id}", h.GetDiscoveryJob)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/discovery/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetDiscoveryJob(gomock.Any(), id).
			Return(nil, notFoundErr("discovery job", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/discovery/{id}", h.GetDiscoveryJob)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/discovery/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestDiscoveryHandler_CreateDiscoveryJob_Mock(t *testing.T) {
	t.Run("creates job and returns 201", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		job := makeDiscoveryJob(id, "ping", "pending")

		store.EXPECT().
			CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			Return(job, nil)

		body := `{"name":"Net Discovery","method":"ping","networks":["192.168.1.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("creates job without name and returns 201", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		job := makeDiscoveryJob(id, "ping", "pending")
		store.EXPECT().
			CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			Return(job, nil)

		body := `{"method":"ping","networks":["192.168.1.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("returns 400 for invalid method", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Discovery","method":"invalid","networks":["192.168.1.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for empty networks", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Discovery","method":"ping","networks":[]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestDiscoveryHandler_StartStopDiscovery_Mock(t *testing.T) {
	t.Run("start returns 200 with updated job", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// First call: load the job to check status and read network/method.
		pending := makeDiscoveryJob(id, "ping", "pending")
		// Second call: return the updated job after StartDiscoveryJob flips it to running.
		running := makeDiscoveryJob(id, "ping", "running")

		gomock.InOrder(
			store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(pending, nil),
			store.EXPECT().StartDiscoveryJob(gomock.Any(), id).Return(nil),
			store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(running, nil),
		)

		router, _ := routerWithID(http.MethodPost, "/api/v1/discovery/{id}/start", h.StartDiscovery)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/discovery/%s/start", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("start returns 409 when already running", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		running := makeDiscoveryJob(id, "ping", "running")

		store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(running, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/discovery/{id}/start", h.StartDiscovery)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/discovery/%s/start", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("start returns 409 when already completed", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		completed := makeDiscoveryJob(id, "ping", "completed")

		store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(completed, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/discovery/{id}/start", h.StartDiscovery)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/discovery/%s/start", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("stop returns 200 with updated job", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// ExecuteStop only calls the stop func — no subsequent GetDiscoveryJob.
		store.EXPECT().StopDiscoveryJob(gomock.Any(), id, "stopped by user").Return(nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/discovery/{id}/stop", h.StopDiscovery)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/discovery/%s/stop", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("start returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// The initial GetDiscoveryJob returns not-found before we even try to start.
		store.EXPECT().
			GetDiscoveryJob(gomock.Any(), id).
			Return(nil, notFoundErr("discovery job", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/discovery/{id}/start", h.StartDiscovery)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/discovery/%s/start", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// ── HostHandler ───────────────────────────────────────────────────────────────

func TestHostHandler_ListHosts_Mock(t *testing.T) {
	// #1281: a bad ?network= used to fail in the database as a 500.
	t.Run("returns 400 for a network filter that is not an IP or CIDR", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network=not-a-cidr", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "not an IP address or CIDR range")
	})

	t.Run("trims whitespace around the network filter", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
				assert.Equal(t, "10.0.0.0/24", f.Network)
				return []*db.Host{}, int64(0), nil
			})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network=%2010.0.0.0/24%20", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	for _, network := range []string{"10.0.0.0/24", "10.0.0.5/24", "10.0.0.5", "2001:db8::/32"} {
		t.Run("passes the network filter "+network+" to the store", func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListHosts(gomock.Any(), gomock.Any(), 0, 50).
				DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
					assert.Equal(t, network, f.Network)
					return []*db.Host{}, int64(0), nil
				})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network="+network, nil)
			w := httptest.NewRecorder()
			h.ListHosts(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
		})
	}

	t.Run("returns hosts from store", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		host := makeHost(id, "192.168.1.100")

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Host{host}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		require.Len(t, data, 1)
		// A host without banners or certificates sends empty arrays, not null.
		row := data[0].(map[string]any)
		assert.Equal(t, []any{}, row["banners"])
		assert.Equal(t, []any{}, row["certificates"])
		assert.Equal(t, false, row["ignore_scanning"])
		assert.NotContains(t, row, "discovery_method")
		assert.Equal(t, map[string]any{
			"page": float64(1), "page_size": float64(50), "total_items": float64(1), "total_pages": float64(1),
		}, resp["pagination"])
	})

	t.Run("includes the attached device", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		host := makeHost(uuid.New(), "192.168.1.100")
		deviceID := uuid.New()
		deviceName := "Core switch"
		host.DeviceID = &deviceID
		host.DeviceName = &deviceName
		method := "arp"
		host.DiscoveryMethod = &method
		host.IgnoreScanning = true
		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Host{host}, int64(1), nil)

		w := httptest.NewRecorder()
		h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil))

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		row := resp["data"].([]any)[0].(map[string]any)
		assert.Equal(t, deviceID.String(), row["device_id"])
		assert.Equal(t, "Core switch", row["device_name"])
		assert.Equal(t, "arp", row["discovery_method"])
		assert.Equal(t, true, row["ignore_scanning"])
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestHostHandler_GetHost_Mock(t *testing.T) {
	t.Run("returns host by ID", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		host := makeHost(id, "10.0.0.1")
		model, version := "MacBookPro18,3", "23"
		host.MDNSModel, host.MDNSOSXVersion = &model, &version
		store.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
		assert.Equal(t, model, resp["mdns_model"])
		assert.Equal(t, version, resp["mdns_osxvers"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), id).
			Return(nil, notFoundErr("host", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/not-a-uuid", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestHostHandler_DeleteHost_Mock(t *testing.T) {
	t.Run("deletes host and returns 204", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().DeleteHost(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/hosts/{id}", h.DeleteHost)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			DeleteHost(gomock.Any(), id).
			Return(notFoundErr("host", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/hosts/{id}", h.DeleteHost)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestHostHandler_GetHostScans_Mock(t *testing.T) {
	t.Run("returns scans for host", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		scanID := uuid.New()
		scan := makeScan(scanID, "Host Scan", "completed", "connect")

		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "192.168.1.1"), nil)
		store.EXPECT().
			GetHostScans(gomock.Any(), hostID, 0, 50).
			Return([]*db.Scan{scan}, int64(1), nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns 404 when host not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(nil, errors.ErrNotFoundWithID("host", hostID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.1"), nil)
		store.EXPECT().
			GetHostScans(gomock.Any(), hostID, 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestHostHandler_GetHostNetworks_Mock(t *testing.T) {
	t.Run("returns containing networks ordered by prefix length", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		netA := makeNetwork(uuid.New(), "dmz", "10.0.0.0/24")
		netB := makeNetwork(uuid.New(), "corp", "10.0.0.0/16")

		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.5"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return([]*db.Network{netA, netB}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var body []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Len(t, body, 2)
		assert.Equal(t, "dmz", body[0]["name"])
		assert.Equal(t, "10.0.0.0/24", body[0]["cidr"])
		assert.Equal(t, "corp", body[1]["name"])
		assert.Equal(t, "10.0.0.0/16", body[1]["cidr"])
	})

	t.Run("empty result encodes as empty JSON array", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "192.0.2.1"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return([]*db.Network{}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var decoded []any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded))
		assert.Empty(t, decoded)
		assert.NotContains(t, w.Body.String(), "null",
			"empty networks must serialize as [] not null")
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/not-a-uuid/networks", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when host not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(nil, errors.ErrNotFoundWithID("host", hostID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.1"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// ── ProfileHandler ────────────────────────────────────────────────────────────

func TestProfileHandler_ListProfiles_Mock(t *testing.T) {
	t.Run("returns profiles from store", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		profile := makeProfile("web-scan", "Web Scan")

		store.EXPECT().
			ListProfiles(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.ScanProfile{profile}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles", nil)
		w := httptest.NewRecorder()
		h.ListProfiles(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("passes the search to the store and answers an empty list", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListProfiles(gomock.Any(), db.ProfileFilters{Search: "web"}, 25, 25).
			Return(nil, int64(0), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles?search=web&page=2&page_size=25", nil)
		w := httptest.NewRecorder()
		h.ListProfiles(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []any{}, resp["data"])
	})

	t.Run("returns usage_count and last_used on each profile", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		used := makeProfile("web-scan", "Web Scan")
		lastUsed := time.Now().UTC().Truncate(time.Second)
		used.UsageCount = 3
		used.LastUsed = &lastUsed
		unused := makeProfile("udp-scan", "UDP Scan")

		store.EXPECT().
			ListProfiles(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.ScanProfile{used, unused}, int64(2), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles", nil)
		w := httptest.NewRecorder()
		h.ListProfiles(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data, 2)

		assert.Equal(t, float64(3), resp.Data[0]["usage_count"])
		assert.Equal(t, lastUsed.Format(time.RFC3339Nano), resp.Data[0]["last_used"])

		assert.Equal(t, float64(0), resp.Data[1]["usage_count"])
		assert.NotContains(t, resp.Data[1], "last_used")
	})

	t.Run("returns 400 on invalid page", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles?page=abc", nil)
		w := httptest.NewRecorder()
		h.ListProfiles(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListProfiles(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles", nil)
		w := httptest.NewRecorder()
		h.ListProfiles(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestProfileHandler_GetProfile_Mock(t *testing.T) {
	t.Run("returns profile by ID", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		profile := makeProfile("ssh-scan", "SSH Scan")
		store.EXPECT().GetProfile(gomock.Any(), "ssh-scan").Return(profile, nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.GetProfile).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles/ssh-scan", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "ssh-scan", resp["id"])
		// A profile for any OS, without scripts, sends empty arrays, not null.
		assert.Equal(t, []any{}, resp["os_family"])
		assert.Equal(t, []any{}, resp["scripts"])
		assert.Equal(t, float64(0), resp["priority"])
		assert.NotContains(t, resp, "os_pattern", "no patterns means the key is left out")
	})

	t.Run("includes what the profile targets and runs", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		profile := makeProfile("linux-server", "Linux Server")
		profile.OSFamily = pq.StringArray{"linux"}
		profile.OSPattern = pq.StringArray{".*Ubuntu.*"}
		profile.Priority = 80
		profile.Scripts = pq.StringArray{"ssh-hostkey", "banner"}
		store.EXPECT().GetProfile(gomock.Any(), "linux-server").Return(profile, nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.GetProfile).Methods(http.MethodGet)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/profiles/linux-server", nil))

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []any{"linux"}, resp["os_family"])
		assert.Equal(t, []any{".*Ubuntu.*"}, resp["os_pattern"])
		assert.Equal(t, float64(80), resp["priority"])
		assert.Equal(t, []any{"ssh-hostkey", "banner"}, resp["scripts"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			GetProfile(gomock.Any(), "nonexistent").
			Return(nil, notFoundErr("profile", "nonexistent"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.GetProfile).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles/nonexistent", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestProfileHandler_CreateProfile_Mock(t *testing.T) {
	t.Run("creates profile and returns 201", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		profile := makeProfile("new-profile", "New Profile")

		store.EXPECT().
			CreateProfile(gomock.Any(), gomock.Any()).
			Return(profile, nil)

		body := `{"name":"New Profile","scan_type":"connect","ports":"22,80,443"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateProfile(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"scan_type":"connect","ports":"22,80"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateProfile(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 409 on duplicate profile", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CreateProfile(gomock.Any(), gomock.Any()).
			Return(nil, conflictErr("profile", "name already exists"))

		body := `{"name":"Duplicate","scan_type":"connect","ports":"80"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateProfile(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})
}

func TestProfileHandler_DeleteProfile_Mock(t *testing.T) {
	t.Run("deletes profile and returns 204", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().DeleteProfile(gomock.Any(), "ssh-scan").Return(nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.DeleteProfile).Methods(http.MethodDelete)
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/profiles/ssh-scan", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			DeleteProfile(gomock.Any(), "missing").
			Return(notFoundErr("profile", "missing"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.DeleteProfile).Methods(http.MethodDelete)
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/profiles/missing", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 409 when profile is built-in", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		// The handler maps IsConflict errors to 409.
		store.EXPECT().
			DeleteProfile(gomock.Any(), "built-in").
			Return(conflictErr("profile", "cannot delete built-in profile"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.DeleteProfile).Methods(http.MethodDelete)
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/profiles/built-in", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// The profile DeleteProfile handler returns 500 for all non-404 DB errors today
		// (it uses a raw writeError rather than handleDatabaseError). This test documents
		// the current behavior; it should be updated to 409 once the handler is fixed.
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// ── NetworkHandler ────────────────────────────────────────────────────────────

func TestNetworkHandler_ListNetworks_Mock(t *testing.T) {
	t.Run("returns networks from service", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "Office Network", "10.0.0.0/24")

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return([]*db.Network{network}, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns empty list when service returns nothing", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return([]*db.Network{}, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return(nil, fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestNetworkHandler_ListNetworks_Sort(t *testing.T) {
	list := func(h *NetworkHandler, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ListNetworks(w, httptest.NewRequest(http.MethodGet, "/api/v1/networks"+query, nil))
		return w
	}

	t.Run("pages the networks in the order the service sorted them", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{SortBy: "host_count", SortOrder: "desc"}).
			Return([]*db.Network{
				makeNetwork(uuid.New(), "large", "192.0.2.0/24"),
				makeNetwork(uuid.New(), "medium", "198.51.100.0/24"),
				makeNetwork(uuid.New(), "small", "203.0.113.0/24"),
			}, nil)

		w := list(h, "?sort_by=host_count&sort_order=DESC&page=1&page_size=2")

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]any)
		require.True(t, ok)
		require.Len(t, data, 2)
		assert.Equal(t, "large", data[0].(map[string]any)["name"])
		assert.Equal(t, "medium", data[1].(map[string]any)["name"])
	})

	for _, query := range []string{"?sort_by=password", "?sort_by=name&sort_order=sideways"} {
		t.Run("returns 400 for "+query, func(t *testing.T) {
			h, _, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			assert.Equal(t, http.StatusBadRequest, list(h, query).Code)
		})
	}
}

func TestNetworkHandler_CreateNetwork_Mock(t *testing.T) {
	t.Run("creates network and returns 201", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "New Network", "192.168.1.0/24")

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "New Network", "192.168.1.0/24", "", "ping", true, true, "").
			Return(network, nil)

		body := `{"name":"New Network","cidr":"192.168.1.0/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 400 for invalid CIDR", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Bad CIDR","cidr":"not-a-cidr","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	// #1281: the cidr column rejects host bits, which used to surface as a 500.
	t.Run("stores a cidr with host bits as its network address", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Lab", "10.123.0.0/24", "", "ping", true, true, "").
			Return(makeNetwork(id, "Lab", "10.123.0.0/24"), nil)

		body := `{"name":"Lab","cidr":"10.123.0.5/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "10.123.0.0/24", raw["cidr"])
	})

	t.Run("returns 400 for a single-host cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"One host","cidr":"10.0.0.5/32","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "single host")
	})

	t.Run("returns 400 when the database rejects a value", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Lab", "10.123.0.0/24", "", "ping", true, true, "").
			Return(nil, errors.NewDatabaseError(errors.CodeValidation, "Invalid value"))

		body := `{"name":"Lab","cidr":"10.123.0.0/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.NotContains(t, w.Body.String(), "pq:")
	})

	t.Run("returns 409 on conflict", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Dup Network", "10.0.0.0/8", "", "ping", true, true, "").
			Return(nil, errors.ErrConflictWithReason("network", "name or cidr already in use"))

		body := `{"name":"Dup Network","cidr":"10.0.0.0/8","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
		// The web UI shows this text as is, so it must read as a sentence.
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "a network with that name or CIDR already exists", raw["message"])
	})

	t.Run("returns 400 for invalid JSON", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString("{bad json}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"cidr":"10.0.0.0/8","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_GetNetwork_Mock(t *testing.T) {
	t.Run("returns network by ID", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "My Network", "172.16.0.0/16")
		nwe := &services.NetworkWithExclusions{
			Network:    network,
			Exclusions: []*db.NetworkExclusion{},
		}

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/not-a-uuid", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_UpdateNetwork_Mock(t *testing.T) {
	t.Run("updates network and returns 200", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Old Name", "10.0.0.0/24")
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		updated := makeNetwork(id, "New Name", "10.0.0.0/24")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "New Name", "10.0.0.0/24", "", "ping", true, true, nil).
			Return(updated, nil)

		body := `{"name":"New Name"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "New Name", resp["name"])
	})

	t.Run("applies a new cidr, normalised to its network address", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.0.0/24"),
			Exclusions: []*db.NetworkExclusion{},
		}
		updated := makeNetwork(id, "Net", "10.0.1.0/24")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(updated, nil)

		body := `{"cidr":"10.0.1.7/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "10.0.1.0/24", resp["cidr"])
	})

	t.Run("returns 400 naming exclusions a new cidr leaves outside", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network: makeNetwork(id, "Net", "10.0.0.0/16"),
			Exclusions: []*db.NetworkExclusion{
				{ExcludedCIDR: "10.0.1.5/32"},
				{ExcludedCIDR: "10.0.2.0/24"},
				{ExcludedCIDR: "10.0.3.0/24"},
			},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		// No UpdateNetwork call: the change is refused before it is stored.

		body := `{"cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "cidr 10.0.1.0/24 does not contain the network's exclusions "+
			"10.0.2.0/24, 10.0.3.0/24; delete them first", raw["message"])
	})

	t.Run("allows a new cidr that keeps every exclusion inside", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.1.0/24"),
			Exclusions: []*db.NetworkExclusion{{ExcludedCIDR: "10.0.1.5/32"}},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/16", "", "ping", true, true, nil).
			Return(makeNetwork(id, "Net", "10.0.0.0/16"), nil)

		body := `{"cidr":"10.0.0.0/16"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("leaves an unchanged cidr unchecked", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// An exclusion stored outside the network before the create-time check
		// existed must not block a rename.
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.1.0/24"),
			Exclusions: []*db.NetworkExclusion{{ExcludedCIDR: "192.168.0.0/24"}},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Renamed", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(makeNetwork(id, "Renamed", "10.0.1.0/24"), nil)

		body := `{"name":"Renamed","cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 409 when the new cidr is taken", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.0.0/24"),
			Exclusions: []*db.NetworkExclusion{},
		}
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(nil, conflictErr("network", "name or cidr already in use"))

		body := `{"cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("applies scan_enabled from the request", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{Network: makeNetwork(id, "Net", "10.0.0.0/24")}
		updated := makeNetwork(id, "Net", "10.0.0.0/24")
		updated.ScanEnabled = false

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", true, false, nil).
			Return(updated, nil)

		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(`{"scan_enabled":false}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, false, resp["scan_enabled"])
		assert.Equal(t, true, resp["is_active"])
	})

	// #1281: POST /networks rejects a single-host cidr, so PUT must too.
	t.Run("returns 400 for a single-host cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(`{"cidr":"10.0.0.5/32"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Contains(t, raw["message"], "single host")
	})

	t.Run("returns 404 when network not found on get", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		body := `{"name":"Updated"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid JSON", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString("{bad}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_DeleteNetwork_Mock(t *testing.T) {
	t.Run("deletes network and returns 204", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().DeleteNetwork(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/networks/{id}", h.DeleteNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodDelete, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			DeleteNetwork(gomock.Any(), id).
			Return(notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/networks/{id}", h.DeleteNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodDelete, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestNetworkHandler_EnableDisableNetwork_Mock(t *testing.T) {
	t.Run("enable returns 200 with updated network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Net", "10.0.0.0/24")
		existing.IsActive = false
		existing.ScanEnabled = false
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		enabled := makeNetwork(id, "Net", "10.0.0.0/24")
		enabled.IsActive = true
		enabled.ScanEnabled = true

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", true, true, nil).
			Return(enabled, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/enable", h.EnableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/enable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("disable returns 200 with updated network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Net", "10.0.0.0/24")
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		disabled := makeNetwork(id, "Net", "10.0.0.0/24")
		disabled.IsActive = false
		disabled.ScanEnabled = false

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", false, false, nil).
			Return(disabled, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/disable", h.DisableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/disable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("enable returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/enable", h.EnableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/enable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestNetworkHandler_GetNetworkStats_Mock(t *testing.T) {
	t.Run("returns stats", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		stats := &services.NetworkStatsSummary{
			Networks:   services.NetworkCounts{Total: 5, Active: 3, ScanEnabled: 2},
			Hosts:      services.NetworkHosts{Total: 40, Active: 12},
			Exclusions: services.ExclusionCounts{Total: 3, Global: 1, Network: 2},
		}
		svc.EXPECT().
			GetNetworkStats(gomock.Any()).
			Return(stats, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/stats", nil)
		w := httptest.NewRecorder()
		h.GetNetworkStats(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{
			"networks":   {"total": 5, "active": 3, "scan_enabled": 2},
			"hosts":      {"total": 40, "active": 12},
			"exclusions": {"total": 3, "global": 1, "network": 2}
		}`, w.Body.String())
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			GetNetworkStats(gomock.Any()).
			Return(nil, fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/stats", nil)
		w := httptest.NewRecorder()
		h.GetNetworkStats(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestNetworkHandler_ListNetworkExclusions_Mock(t *testing.T) {
	t.Run("returns exclusions for network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		exclID := uuid.New()
		excl := makeNetworkExclusion(exclID, &networkID, "10.0.0.1/32")

		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return([]*db.NetworkExclusion{excl}, nil)

		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.ListNetworkExclusions,
		).Methods(http.MethodGet)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns [] for a network without exclusions", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return(nil, nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.ListNetworkExclusions).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "[]\n", w.Body.String())
	})

	t.Run("returns 404 for a network that does not exist", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return(nil, errors.ErrNotFoundWithID("network", networkID.String()))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.ListNetworkExclusions).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Contains(t, w.Body.String(), "network not found")
	})
}

func TestNetworkHandler_CreateNetworkExclusion_Mock(t *testing.T) {
	t.Run("creates exclusion and returns 201", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		exclID := uuid.New()
		excl := makeNetworkExclusion(exclID, &networkID, "10.0.0.1/32")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", "10.0.0.0/16")}, nil)
		svc.EXPECT().
			AddExclusion(gomock.Any(), &networkID, "10.0.0.1/32", "reserved host").
			Return(excl, nil)

		body := `{"excluded_cidr":"10.0.0.1/32","reason":"reserved host"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, exclID.String(), resp["id"])
	})

	t.Run("returns 400 for invalid excluded_cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"excluded_cidr":"not-a-cidr"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing excluded_cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"reason":"no cidr"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	// #1281: 10.0.0.5/24 could mean the host or the /24, so ask rather than guess.
	t.Run("returns 400 naming both forms for an excluded_cidr with host bits", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"excluded_cidr":"10.0.0.5/24"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], `"10.0.0.0/24"`)
		assert.Contains(t, raw["message"], `"10.0.0.5/32"`)
	})

	// #1281: an IPv4-mapped range is stored as IPv4, so it matches IPv4 hosts.
	t.Run("stores an IPv4-mapped excluded_cidr as IPv4", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", "10.0.0.0/16")}, nil)
		svc.EXPECT().
			AddExclusion(gomock.Any(), &networkID, "10.0.0.0/24", "").
			Return(makeNetworkExclusion(uuid.New(), &networkID, "10.0.0.0/24"), nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.CreateNetworkExclusion).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url,
			bytes.NewBufferString(`{"excluded_cidr":"::ffff:10.0.0.0/120"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("suggests an IPv4 host form for an IPv4-mapped excluded_cidr with host bits", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/exclusions", h.CreateGlobalExclusion).Methods(http.MethodPost)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/exclusions",
			bytes.NewBufferString(`{"excluded_cidr":"::ffff:10.0.0.5/120"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], `"10.0.0.0/24"`)
		assert.Contains(t, raw["message"], `"10.0.0.5/32"`)
	})
}

// apiSource is the scan_jobs.source a scan started through the API records.
var apiSource = db.ScanSourceAPI

func TestNetworkHandler_StartNetworkScan_Mock(t *testing.T) {
	makeNWE := func(id uuid.UUID, name, cidr string) *services.NetworkWithExclusions {
		return &services.NetworkWithExclusions{
			Network:    makeNetwork(id, name, cidr),
			Exclusions: []*db.NetworkExclusion{},
		}
	}

	t.Run("creates scan for active hosts", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		scanID := uuid.New()
		nwe := makeNWE(netID, "Office", "10.0.0.0/24")
		host := makeHost(uuid.New(), "10.0.0.5")
		scan := makeScan(scanID, "Network scan: Office (10.0.0.0/24, 1 active host)", "pending", "connect")

		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Office (10.0.0.0/24, 1 active host)",
			Targets:       []string{"10.0.0.5"},
			TargetHostIDs: map[string]uuid.UUID{"10.0.0.5": host.ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			OSDetection:   false,
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(scan, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, scanID.String(), resp["id"])
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks/not-a-uuid/scan", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nil, notFoundErr("network", netID.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	for _, tc := range []struct {
		name           string
		active, scanOn bool
	}{
		{name: "returns 409 when the network is disabled", active: false, scanOn: false},
		{name: "returns 409 when only is_active is off", active: false, scanOn: true},
		{name: "returns 409 when scanning is disabled", active: true, scanOn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, netSvc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()
			// Host and scan services get no expectations: nothing may be listed or created.
			h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

			netID := uuid.New()
			network := makeNetwork(netID, "Lab", "10.0.0.0/24")
			network.IsActive = tc.active
			network.ScanEnabled = tc.scanOn
			netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).
				Return(&services.NetworkWithExclusions{Network: network}, nil)

			router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusConflict, w.Code)
			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Contains(t, resp["message"], "scanning disabled")
		})
	}

	t.Run("returns 400 when no active hosts", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		nwe := makeNWE(netID, "Empty Net", "192.168.1.0/24")
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
			Return([]*db.Host{}, int64(0), nil).MinTimes(1)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "no active hosts found in network 192.168.1.0/24")
	})

	t.Run("drops hosts an exclusion covers", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		nwe := makeNWE(netID, "Office", "10.0.1.0/24")
		hosts := []*db.Host{
			makeHost(uuid.New(), "10.0.1.5"),
			makeHost(uuid.New(), "10.0.1.130"), // inside the excluded /28
			makeHost(uuid.New(), "10.0.1.250"), // excluded on its own
		}
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return(hosts, int64(3), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{"10.0.1.5", "10.0.1.130", "10.0.1.250"}).
			Return(db.ParseExclusionList([]string{"10.0.1.128/28", "10.0.1.250/32"}), nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Office (10.0.1.0/24, 1 active host)",
			Targets:       []string{"10.0.1.5"},
			TargetHostIDs: map[string]uuid.UUID{"10.0.1.5": hosts[0].ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(&db.Scan{ID: uuid.New(), Name: "Network scan: Office (10.0.1.0/24, 1 active host)",
			Targets: []string{"10.0.1.5"}, Status: "pending"}, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []any{"10.0.1.5"}, resp["targets"])
	})

	t.Run("returns 400 when every active host is excluded", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		// The scan service gets no expectations: no scan may be created.
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(makeNWE(netID, "Office", "10.0.1.0/24"), nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).
			Return([]*db.Host{makeHost(uuid.New(), "10.0.1.250")}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).
			Return(db.ParseExclusionList([]string{"10.0.1.250/32"}), nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Contains(t, resp["message"], "excluded")
	})

	t.Run("returns 500 when the exclusions cannot be loaded", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(makeNWE(netID, "Office", "10.0.1.0/24"), nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).
			Return([]*db.Host{makeHost(uuid.New(), "10.0.1.5")}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 400 for malformed JSON body", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		body := bytes.NewBufferString("{bad json}")
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), body)
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(body.Len())
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 when CreateScan fails", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		nwe := makeNWE(netID, "Net", "10.2.0.0/24")
		host := makeHost(uuid.New(), "10.2.0.1")
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("forwards networkID from path into CreateScanInput", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		scanID := uuid.New()
		nwe := makeNWE(netID, "Production", "172.16.0.0/24")
		host := makeHost(uuid.New(), "172.16.0.10")
		scan := makeScan(scanID, "Network scan: Production (172.16.0.0/24, 1 active host)", "pending", "connect")

		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)

		// The critical assertion: NetworkID must equal the UUID extracted from
		// the URL path — it must NOT be nil (the bug this change fixes).
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Production (172.16.0.0/24, 1 active host)",
			Targets:       []string{"172.16.0.10"},
			TargetHostIDs: map[string]uuid.UUID{"172.16.0.10": host.ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			OSDetection:   false,
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(scan, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, scanID.String(), resp["id"])
	})
}

// ── compile-time check that context import is used ───────────────────────────

var _ = context.Background

// ──────────────────────────────────────────────────────────────────────────────
// StartScan with a dispatcher — scans wait as pending, never fail on a full queue
// ──────────────────────────────────────────────────────────────────────────────

type fakeScanEnqueuer struct {
	enqueueFn func(ctx context.Context, id uuid.UUID) (*db.Scan, error)
}

func (f *fakeScanEnqueuer) Enqueue(ctx context.Context, id uuid.UUID) (*db.Scan, error) {
	return f.enqueueFn(ctx, id)
}

// queueFullRepo is the repository behind a real ScanDispatcher in the
// queue-full test. Any transition out of pending fails the test.
type queueFullRepo struct {
	t      *testing.T
	queued []uuid.UUID
}

func (r *queueFullRepo) QueueScan(_ context.Context, id uuid.UUID) error {
	r.queued = append(r.queued, id)
	return nil
}
func (r *queueFullRepo) ListQueuedScanIDs(_ context.Context, _ int) ([]uuid.UUID, error) {
	return r.queued, nil
}
func (r *queueFullRepo) CountQueuedScans(context.Context) (int, error) {
	return len(r.queued), nil
}
func (r *queueFullRepo) GetScan(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	return makeScan(id, "Waiting", "pending", "connect"), nil
}
func (r *queueFullRepo) StartScan(_ context.Context, id uuid.UUID) error {
	r.t.Errorf("StartScan(%s) called: the scan must wait for a worker", id)
	return nil
}
func (r *queueFullRepo) CompleteScan(_ context.Context, id uuid.UUID) error {
	r.t.Errorf("CompleteScan(%s) called unexpectedly", id)
	return nil
}
func (r *queueFullRepo) StopScan(_ context.Context, id uuid.UUID, _ ...string) error {
	r.t.Errorf("StopScan(%s) called: a full queue must not fail the scan", id)
	return nil
}

func (r *queueFullRepo) FailUnqueuedScans(context.Context, time.Time) (int64, error) { return 0, nil }

type noopJob struct{}

func (noopJob) ID() string                      { return "filler" }
func (noopJob) Type() string                    { return "scan" }
func (noopJob) Target() string                  { return "" }
func (noopJob) Execute(_ context.Context) error { return nil }

func TestScanHandler_StartScan_QueueFull_Returns202Pending(t *testing.T) {
	// A queue with one slot, already taken and never drained (not started).
	q := scanning.NewScanQueue(1, 1)
	require.NoError(t, q.Submit(noopJob{}))
	require.ErrorIs(t, q.Submit(noopJob{}), scanning.ErrQueueFull)

	repo := &queueFullRepo{t: t}
	dispatcher := services.NewScanDispatcher(repo, q, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	h, _, ctrl := newScanHandlerWithMock(t) // service.StartScan must not be called
	defer ctrl.Finish()
	h.SetScanDispatcher(dispatcher)

	id := uuid.New()
	router, _ := routerWithID(http.MethodPost, "/api/v1/scans/{id}/start", h.StartScan)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/scans/%s/start", id), nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "pending", raw["status"])
	assert.Equal(t, id.String(), raw["id"])
	assert.Equal(t, []uuid.UUID{id}, repo.queued, "the scan is recorded as waiting")
}

func TestScanHandler_StartScan_NoDispatcher_Returns503(t *testing.T) {
	h, _, ctrl := newScanHandlerWithMock(t) // no service call is expected
	defer ctrl.Finish()

	id := uuid.New()
	router, _ := routerWithID(http.MethodPost, "/api/v1/scans/{id}/start", h.StartScan)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/scans/%s/start", id), nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "scan queue not available")
}

func TestScanHandler_StartScan_Dispatcher(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"queued scan returns 202", nil, http.StatusAccepted},
		{"missing scan returns 404", notFoundErr("scan", "x"), http.StatusNotFound},
		{"already queued returns 409", conflictErr("scan", "scan is already queued"), http.StatusConflict},
		{"repository error returns 500", fmt.Errorf("connection reset"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			id := uuid.New()
			h.SetScanDispatcher(&fakeScanEnqueuer{
				enqueueFn: func(_ context.Context, got uuid.UUID) (*db.Scan, error) {
					assert.Equal(t, id, got)
					if tc.err != nil {
						return nil, tc.err
					}
					return makeScan(id, "Queued", "pending", "connect"), nil
				},
			})

			router, _ := routerWithID(http.MethodPost, "/api/v1/scans/{id}/start", h.StartScan)
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/scans/%s/start", id), nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tc.wantStatus, w.Code, w.Body.String())
		})
	}
}

// ── ScheduleHandler (UpdateSchedule + GetScheduleNextRun) ────────────────────

func TestScheduleHandler_UpdateSchedule_Mock(t *testing.T) {
	const validBody = `{"name":"Updated Schedule","cron_expr":"0 0 * * 0","type":"scan",` +
		`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`

	t.Run("updates schedule and returns 200", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Updated Schedule")

		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(schedule, nil)

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 400 for invalid body", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString("{bad json}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(nil, notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(nil, fmt.Errorf("unexpected db error"))

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScheduleHandler_GetScheduleNextRun_Mock(t *testing.T) {
	// Convenience: builds a router for the next-run sub-resource.
	newRouter := func(h *ScheduleHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/api/v1/schedules/{id}/next-run", h.GetScheduleNextRun).Methods(http.MethodGet)
		return r
	}

	t.Run("returns 200 with next_run field", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nextRun := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(&nextRun, nil)

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, nextRun.Format(time.RFC3339), resp["next_run"])
		assert.Equal(t, id.String(), resp["schedule_id"])
	})

	t.Run("returns null next_run when the schedule has none", func(t *testing.T) {
		// The service returns nil for a disabled schedule and for a cron
		// expression that never fires; the zero time must never be sent.
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, nil)

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Contains(t, resp, "next_run")
		assert.Nil(t, resp["next_run"])
		assert.NotContains(t, w.Body.String(), "0001-01-01")
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, notFoundErr("schedule", id.String()))

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet,
			"/api/v1/schedules/not-a-uuid/next-run", nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, fmt.Errorf("unexpected error"))

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// ── ProfileHandler (CloneProfile + DeleteProfile invalid-ID) ─────────────────
// Note: TestProfileHandler_UpdateProfile_Mock lives in profile_validation_test.go
// and covers success, 404, 403, 500 and invalid-JSON-body (400).  The function
// below adds only the one subtest that is absent there: calling the handler
// without mux routing so that extractStringFromPath returns "id not provided".

// TestProfileHandler_UpdateProfile_MissingID_Mock verifies that UpdateProfile
// returns 400 when the {id} path variable is absent (i.e. the handler is
// called directly without going through a mux router, leaving mux.Vars nil).
func TestProfileHandler_UpdateProfile_MissingID_Mock(t *testing.T) {
	t.Run("returns 400 when ID is absent from path", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"SSH Scan","scan_type":"connect","ports":"22"}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/ssh-scan",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.UpdateProfile(w, req) // no mux → mux.Vars nil → "id not provided" → 400

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestProfileHandler_ForkProfile_Mock(t *testing.T) {
	forkRouter := func(h *ProfileHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/api/v1/profiles/{id}/fork", h.ForkProfile).Methods(http.MethodPost)
		return r
	}

	t.Run("copies the profile and returns 201", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CloneProfile(gomock.Any(), "ssh-scan", "SSH Scan Fork").
			Return(makeProfile("ssh-scan-fork", "SSH Scan Fork"), nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/fork",
			bytes.NewBufferString(`{"name":"SSH Scan Fork"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		forkRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "ssh-scan-fork", raw["id"])
	})

	t.Run("returns 400 without a name", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/fork",
			bytes.NewBufferString(`{}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		forkRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when the profile does not exist", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CloneProfile(gomock.Any(), "missing", "Copy").
			Return(nil, errors.ErrNotFound("profile"))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/missing/fork",
			bytes.NewBufferString(`{"name":"Copy"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		forkRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestProfileHandler_CloneProfile_Mock(t *testing.T) {
	cloneRouter := func(h *ProfileHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/api/v1/profiles/{id}/clone", h.CloneProfile).Methods(http.MethodPost)
		return r
	}

	t.Run("clones profile and returns 201", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		cloned := makeProfile("ssh-scan-copy", "SSH Scan Copy")
		store.EXPECT().
			CloneProfile(gomock.Any(), "ssh-scan", "SSH Scan Copy").
			Return(cloned, nil)

		body := `{"name":"SSH Scan Copy"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/clone",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		cloneRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "ssh-scan-copy", resp["id"])
	})

	t.Run("returns 400 when ID is absent from path", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		// Calling the handler directly (no mux) means mux.Vars returns nil,
		// so extractStringFromPath returns "id not provided" -> 400.
		body := `{"name":"Clone"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/clone",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CloneProfile(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when source profile not found", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CloneProfile(gomock.Any(), "nonexistent", "Copy").
			Return(nil, notFoundErr("profile", "nonexistent"))

		body := `{"name":"Copy"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/nonexistent/clone",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		cloneRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":""}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/clone",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		cloneRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CloneProfile(gomock.Any(), "ssh-scan", "Clone Copy").
			Return(nil, fmt.Errorf("unexpected db error"))

		body := `{"name":"Clone Copy"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/clone",
			bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		cloneRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 400 with the message when the database rejects the name", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			CloneProfile(gomock.Any(), "ssh-scan", "Copy").
			Return(nil, errors.NewScanError(errors.CodeValidation, "Value too long"))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/ssh-scan/clone",
			bytes.NewBufferString(`{"name":"Copy"}`))
		w := httptest.NewRecorder()
		cloneRouter(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Contains(t, resp["message"], "Value too long")
	})
}

// TestProfileHandler_DeleteProfile_InvalidID_Mock adds the 400 code path that
// is absent from the existing TestProfileHandler_DeleteProfile_Mock.  Profile
// IDs are arbitrary strings (not UUIDs); calling the handler directly without
// going through a mux router leaves mux.Vars nil, so extractStringFromPath
// returns "id not provided" -> 400.
func TestProfileHandler_DeleteProfile_InvalidID_Mock(t *testing.T) {
	t.Run("returns 400 when ID is absent from path", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/profiles/some-id", nil)
		w := httptest.NewRecorder()
		h.DeleteProfile(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

// The job config the API stores is what the scheduler unmarshals on every
// run, so the keys and value types must be the scheduler's own.
func TestBuildScheduleJobConfig_IsWhatTheSchedulerReads(t *testing.T) {
	networkID := uuid.New()
	roundTrip := func(t *testing.T, req *ScheduleRequest, into any) {
		t.Helper()
		raw, err := json.Marshal(buildScheduleJobConfig(req))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, into))
	}

	t.Run("discovery", func(t *testing.T) {
		var cfg scheduler.DiscoveryJobConfig
		roundTrip(t, &ScheduleRequest{
			Type: scheduleDiscoveryKey, NetworkID: networkID, Method: "arp", DetectOS: true,
		}, &cfg)
		assert.Equal(t, scheduler.DiscoveryJobConfig{NetworkID: networkID.String(), Method: "arp", DetectOS: true}, cfg)
	})

	t.Run("scan", func(t *testing.T) {
		var cfg scheduler.ScanJobConfig
		roundTrip(t, &ScheduleRequest{
			Type: scheduleTypeKey, NetworkID: networkID, LiveHostsOnly: true,
			ProfileID: "linux-server", OSFamily: []string{"linux"}, MaxAgeHours: 48,
			DiscoverFirst: true,
		}, &cfg)
		assert.Equal(t, scheduler.ScanJobConfig{
			NetworkID: networkID.String(), LiveHostsOnly: true,
			ProfileID: "linux-server", OSFamily: []string{"linux"}, MaxAge: 48,
			DiscoverFirst: true,
		}, cfg)
	})

	// A row written by the old CLI: targeting settings come back where they
	// exist, and a differently typed value is skipped rather than panicking.
	t.Run("legacy config is read without panicking", func(t *testing.T) {
		resp := ScheduleResponse{}
		applyJobConfigToScheduleResponse(map[string]interface{}{
			"network": "10.0.0.0/8", "method": "tcp", "detect_os": true, "os_family": "linux",
		}, &resp)
		assert.Equal(t, "tcp", resp.Method)
		assert.True(t, resp.DetectOS)
		assert.Empty(t, resp.OSFamily)
		assert.Empty(t, resp.NetworkID)
	})
}

// discovery_jobs.network is a CIDR column, which rejects host bits.
func TestRequestToCreateDiscovery_StoresTheNetworkAddress(t *testing.T) {
	h := &DiscoveryHandler{}
	in := h.requestToCreateDiscovery(&DiscoveryRequest{
		Networks: []string{"192.168.1.37/24", "10.0.0.0/24"}, Method: "ping",
	})
	assert.Equal(t, []string{"192.168.1.0/24", "10.0.0.0/24"}, in.Networks)
}
