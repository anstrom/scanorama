package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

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
