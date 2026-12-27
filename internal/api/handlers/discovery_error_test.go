package handlers

import (
	"context"
	"encoding/json"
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
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

// A failed discovery job's reason is returned as last_error by
// GET /discovery/{id} and GET /discovery (#1308).
func TestDiscoveryHandler_FailedJobReason(t *testing.T) {
	now := time.Now().UTC()
	reason := "network size too large (/8), maximum allowed is /16"

	failedJob := func(id uuid.UUID) *db.DiscoveryJob {
		job := buildDiscoveryJob(id, db.DiscoveryJobStatusFailed, now)
		job.ErrorMessage = &reason
		return job
	}

	t.Run("GET /discovery/{id} returns last_error", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().GetDiscoveryJob(gomock.Any(), id).Return(failedJob(id), nil)

		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}", h.GetDiscoveryJob).Methods("GET")
		req := httptest.NewRequest("GET", "/discovery/"+id.String(), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "failed", raw["status"])
		assert.Equal(t, reason, raw["last_error"])
	})

	t.Run("GET /discovery returns last_error only for the failed job", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		failed := failedJob(uuid.New())
		completed := buildDiscoveryJob(uuid.New(), db.DiscoveryJobStatusCompleted, now)
		store.EXPECT().
			ListDiscoveryJobs(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.DiscoveryJob{failed, completed}, int64(2), nil)

		req := httptest.NewRequest("GET", "/api/v1/discovery", nil)
		w := httptest.NewRecorder()
		h.ListDiscoveryJobs(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		data := raw["data"].([]any)
		require.Len(t, data, 2)
		assert.Equal(t, reason, data[0].(map[string]any)["last_error"])
		assert.NotContains(t, data[1].(map[string]any), "last_error")
	})
}

// A discovery run that fails records the error as the job's reason.
func TestDiscoveryJob_ExecuteRecordsFailureReason(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)

	jobID := uuid.New()
	// The engine refuses a /8 before running nmap, so this fails without
	// touching the network or a database.
	store.EXPECT().
		StopDiscoveryJob(gomock.Any(), jobID, "network size too large (/8), maximum allowed is /16").
		Return(nil)

	job := &discoveryJob{
		id:        jobID.String(),
		jobID:     jobID,
		network:   "10.0.0.0/8",
		method:    db.DiscoveryMethodTCP,
		engine:    discovery.NewEngine(nil),
		database:  store,
		logger:    createTestLogger(),
		cancelCtx: context.Background(),
		cleanup:   func() {},
	}

	err := job.Execute(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "network size too large")
}

// A run whose job a user stopped leaves the row alone: the stop already
// recorded "stopped by user", and the run's own error (here the size check)
// must not replace it.
func TestDiscoveryJob_ExecuteAfterUserStopLeavesRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl) // no calls expected

	stopped, stop := context.WithCancel(context.Background())
	stop()
	jobID := uuid.New()
	job := &discoveryJob{
		id:        jobID.String(),
		jobID:     jobID,
		network:   "10.0.0.0/8",
		method:    db.DiscoveryMethodTCP,
		engine:    discovery.NewEngine(nil),
		database:  store,
		logger:    createTestLogger(),
		cancelCtx: stopped,
		cleanup:   func() {},
	}

	require.ErrorIs(t, job.Execute(context.Background()), scanning.ErrScanStopped)
}

// StopDiscovery ends the row before it cancels the run, and leaves the run
// going when the row could not be ended.
func TestDiscoveryHandler_StopDiscovery_EndsRowBeforeCancelling(t *testing.T) {
	stopRoute := func(h *DiscoveryHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}/stop", h.StopDiscovery).Methods("POST")
		return r
	}

	t.Run("cancels the run after the row is stopped", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		runCtx, cancel, done := h.runs.start(jobID)
		defer cancel()
		defer done()

		store.EXPECT().
			StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").
			DoAndReturn(func(context.Context, uuid.UUID, string) error {
				assert.NoError(t, runCtx.Err(), "the run must not be canceled before the row is stopped")
				return nil
			})

		w := httptest.NewRecorder()
		stopRoute(h).ServeHTTP(w, httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil))

		require.Equal(t, http.StatusOK, w.Code)
		assert.ErrorIs(t, runCtx.Err(), context.Canceled)
		assert.False(t, h.runs.running(jobID), "a stopped run is unregistered")
	})

	t.Run("keeps the run when the row cannot be stopped", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerMock(t)
		defer ctrl.Finish()

		jobID := uuid.New()
		runCtx, cancel, done := h.runs.start(jobID)
		defer cancel()
		defer done()

		store.EXPECT().
			StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").
			Return(errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"))

		w := httptest.NewRecorder()
		stopRoute(h).ServeHTTP(w, httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NoError(t, runCtx.Err(), "a run whose row is still running must keep going")
	})
}

// Stopping a job that is not running is 409 when the job exists and 404 when
// it does not.
func TestDiscoveryHandler_StopDiscovery_NotRunning(t *testing.T) {
	stopRoute := func(h *DiscoveryHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/discovery/{id}/stop", h.StopDiscovery).Methods("POST")
		return r
	}

	tests := []struct {
		name        string
		job         *db.DiscoveryJob
		getErr      error
		wantCode    int
		wantMessage string
	}{
		{
			name:        "completed job is 409",
			job:         &db.DiscoveryJob{Status: db.DiscoveryJobStatusCompleted},
			wantCode:    http.StatusConflict,
			wantMessage: "discovery job has already completed",
		},
		{
			name:        "failed job is 409",
			job:         &db.DiscoveryJob{Status: db.DiscoveryJobStatusFailed},
			wantCode:    http.StatusConflict,
			wantMessage: "discovery job is not running (status failed)",
		},
		{
			name:        "pending job is 409",
			job:         &db.DiscoveryJob{Status: db.DiscoveryJobStatusPending},
			wantCode:    http.StatusConflict,
			wantMessage: "discovery job is not running (status pending)",
		},
		{
			name:        "job started meanwhile is 409",
			job:         &db.DiscoveryJob{Status: db.DiscoveryJobStatusRunning},
			wantCode:    http.StatusConflict,
			wantMessage: "discovery job started while it was being stopped; try again",
		},
		{
			name:     "missing job is 404",
			getErr:   errors.ErrNotFoundWithID("discovery job", "x"),
			wantCode: http.StatusNotFound,
		},
		{
			name:     "database error on the lookup is 500",
			getErr:   errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"),
			wantCode: http.StatusInternalServerError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, store, ctrl := newDiscoveryHandlerMock(t)
			defer ctrl.Finish()

			jobID := uuid.New()
			store.EXPECT().
				StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").
				Return(errors.ErrNotFoundWithID("discovery job", jobID.String()))
			store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(tt.job, tt.getErr)

			w := httptest.NewRecorder()
			stopRoute(h).ServeHTTP(w, httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil))

			require.Equal(t, tt.wantCode, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			if tt.wantMessage != "" {
				assert.Equal(t, "Conflict", raw["error"])
				assert.Equal(t, tt.wantMessage, raw["message"])
			}
		})
	}
}
