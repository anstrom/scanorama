// Package handlers — mock-based unit tests for DiscoveryHandler methods:
// StartDiscovery and StopDiscovery.
package handlers

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// ── helpers ───────────────────────────────────────────────────────────────────

func newDiscoveryHandlerMock(t *testing.T) (*DiscoveryHandler, *mocks.MockDiscoveryStore, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	h := NewDiscoveryHandler(store, createTestLogger(), metrics.NewRegistry()).
		WithHostNames(services.NewHostNamer(stubHostIdentities{}, nil))
	return h, store, ctrl
}

func buildDiscoveryJob(id uuid.UUID, status string, now time.Time) *db.DiscoveryJob {
	_, ipNet, _ := net.ParseCIDR("10.0.0.0/16")
	return &db.DiscoveryJob{
		ID:        id,
		Network:   db.NetworkAddr{IPNet: *ipNet},
		Method:    "ping",
		Status:    status,
		CreatedAt: now,
	}
}

// ── TestDiscoveryHandler_StartDiscovery ───────────────────────────────────────

func TestDiscoveryHandler_StartDiscovery(t *testing.T) {
	now := time.Now().UTC()

	route := func(h *DiscoveryHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}/start", h.StartDiscovery).Methods("POST")
		return r
	}

	t.Run("returns 400 on invalid UUID", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest("POST", "/discovery/not-a-uuid/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when job not found", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		store.EXPECT().
			GetDiscoveryJob(gomock.Any(), jobID).
			Return(nil, errors.NewDatabaseError(errors.CodeNotFound, "not found"))

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 409 when already running", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusRunning, now)
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("returns 409 when already completed", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusCompleted, now)
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("answers a refused start by its cause", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			err     error
			status  int
			message string
		}{
			{"stopped job",
				errors.NewScanError(errors.CodeConflict, `discovery job is in state "failed", expected "pending"`),
				http.StatusConflict, `discovery job is in state "failed", expected "pending"`},
			{"job deleted meanwhile", errors.ErrNotFoundWithID("discovery job", "x"),
				http.StatusNotFound, "discovery job not found"},
			{"database failure", errors.NewDatabaseError(errors.CodeDatabaseQuery, "database operation failed"),
				http.StatusInternalServerError, "failed to start discovery job: database operation failed"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h, store, ctrl := newDiscoveryHandlerMock(t)
				defer ctrl.Finish()

				jobID := uuid.New()
				// Pending when read; the refusal is what happened meanwhile.
				job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, now)
				store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)
				store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(tc.err)

				req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
				w := httptest.NewRecorder()
				route(h).ServeHTTP(w, req)

				require.Equal(t, tc.status, w.Code, w.Body.String())
				var resp map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
				assert.Contains(t, resp["message"], tc.message)
			})
		}
	})

	t.Run("names the status of a job that cannot start before judging its network", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, "failed", now)
		_, wide, err := net.ParseCIDR("198.18.0.0/15")
		require.NoError(t, err)
		job.Network = db.NetworkAddr{IPNet: *wide}
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, `discovery job is in state "failed", expected "pending"`, resp["message"])
	})

	t.Run("returns 400 when the job's network is larger than the discovery limit", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, now)
		_, wide, _ := net.ParseCIDR("10.0.0.0/8")
		job.Network = db.NetworkAddr{IPNet: *wide}
		// No StartDiscoveryJob: the job must stay pending.
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Contains(t, resp["message"], "network size too large (/8)")
	})

	t.Run("returns 500 when StartDiscoveryJob fails", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, now)

		gomock.InOrder(
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil),
			store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(
				errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"),
			),
		)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 500 when second GetDiscoveryJob fails", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, now)

		gomock.InOrder(
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil),
			store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(nil),
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(
				nil, errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"),
			),
		)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 200 on success — no engine", func(t *testing.T) {
		// engine is nil (not set via WithEngine), so the goroutine path is skipped.
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		pending := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, now)
		running := buildDiscoveryJob(jobID, db.DiscoveryJobStatusRunning, now)

		gomock.InOrder(
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(pending, nil),
			store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(nil),
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(running, nil),
		)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)

		var resp DiscoveryResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, jobID, resp.ID)
		assert.Equal(t, db.DiscoveryJobStatusRunning, resp.Status)
	})
}

// ── TestDiscoveryHandler_StopDiscovery ───────────────────────────────────────

func TestDiscoveryHandler_StopDiscovery(t *testing.T) {
	route := func(h *DiscoveryHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}/stop", h.StopDiscovery).Methods("POST")
		return r
	}

	t.Run("returns 400 on invalid UUID", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest("POST", "/discovery/not-a-uuid/stop", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when job not found", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		store.EXPECT().
			StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").
			Return(errors.NewDatabaseError(errors.CodeNotFound, "not found"))
		store.EXPECT().
			GetDiscoveryJob(gomock.Any(), jobID).
			Return(nil, errors.NewDatabaseError(errors.CodeNotFound, "not found"))

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on database error", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		store.EXPECT().
			StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").
			Return(errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"))

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 200 on success", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		store.EXPECT().StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").Return(nil)

		req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)

		var resp map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, "stopped", resp["status"])
		assert.Equal(t, jobID.String(), resp["id"])
		assert.Equal(t, "discovery job has been stopped", resp["message"])
		assert.Contains(t, resp, "timestamp")
		assert.Contains(t, resp, "request_id")
	})
}

// ── TestDiscoveryHandler_GetDiscoveryJob_UpdatedAt ────────────────────────────

func TestDiscoveryHandler_GetDiscoveryJob_UpdatedAt(t *testing.T) {
	route := func(h *DiscoveryHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}", h.GetDiscoveryJob).Methods("GET")
		return r
	}

	t.Run("reports the job's own updated_at", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		updated := created.Add(90 * time.Second)
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusCompleted, created)
		job.UpdatedAt = updated
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("GET", "/discovery/"+jobID.String(), nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, created.Format(time.RFC3339), raw["created_at"])
		assert.Equal(t, updated.Format(time.RFC3339), raw["updated_at"])
		assert.Equal(t, false, raw["unprivileged"])
	})

	// #1376: a run whose nmap had no raw sockets says so.
	t.Run("reports an unprivileged run", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusCompleted, time.Now().UTC())
		job.Unprivileged = true
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil)

		req := httptest.NewRequest("GET", "/discovery/"+jobID.String(), nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, true, raw["unprivileged"])
	})

	t.Run("returns 400 for an invalid ID", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest("GET", "/discovery/not-a-uuid", nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when the job does not exist", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).
			Return(nil, errors.ErrNotFoundWithID("discovery job", jobID.String()))

		req := httptest.NewRequest("GET", "/discovery/"+jobID.String(), nil)
		w := httptest.NewRecorder()
		route(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// A network's discovery history says which runs had no raw sockets (#1376).
func TestDiscoveryJobToResponse_Unprivileged(t *testing.T) {
	job := buildDiscoveryJob(uuid.New(), db.DiscoveryJobStatusCompleted, time.Now().UTC())
	assert.False(t, discoveryJobToResponse(job).Unprivileged)
	job.Unprivileged = true
	assert.True(t, discoveryJobToResponse(job).Unprivileged)
}

// A network's discovery history says which runs another machine sent in.
func TestDiscoveryJobToResponse_Remote(t *testing.T) {
	job := buildDiscoveryJob(uuid.New(), db.DiscoveryJobStatusCompleted, time.Now().UTC())
	for _, remote := range []bool{false, true} {
		job.Remote = remote
		body, err := json.Marshal(discoveryJobToResponse(job))
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		assert.Equal(t, remote, raw["remote"])
	}
}
