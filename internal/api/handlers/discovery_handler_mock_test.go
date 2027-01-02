package handlers

import (
	"bytes"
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
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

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

		body := `{"method":"ping","networks":["192.168.1.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.NotContains(t, raw, "name")
	})

	t.Run("returns 400 for the removed name field", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Sweep","method":"ping","networks":["192.0.2.0/24"]}`
		router := mux.NewRouter()
		router.HandleFunc("/api/v1/discovery", h.CreateDiscoveryJob).Methods(http.MethodPost)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, decodeErrorBody(t, w), `unknown field "name"`)
	})

	t.Run("returns 400 for invalid method", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"method":"invalid","networks":["192.168.1.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for empty networks", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"method":"ping","networks":[]}`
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

func TestRequestToCreateDiscovery_StoresTheNetworkAddress(t *testing.T) {
	h := &DiscoveryHandler{}
	in := h.requestToCreateDiscovery(&DiscoveryRequest{
		Networks: []string{"192.168.1.37/24", "10.0.0.0/24"}, Method: "ping",
	})
	assert.Equal(t, []string{"192.168.1.0/24", "10.0.0.0/24"}, in.Networks)
}
