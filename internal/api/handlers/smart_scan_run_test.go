package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

type mockSmartRun struct {
	call func(context.Context, uuid.UUID) (services.SmartRunResponse, error)
}

func (m mockSmartRun) Start(ctx context.Context, id uuid.UUID) (services.SmartRunResponse, error) {
	return m.call(ctx, id)
}

func (m mockSmartRun) Latest(ctx context.Context, id uuid.UUID) (services.SmartRunResponse, error) {
	return m.call(ctx, id)
}

func (m mockSmartRun) Get(ctx context.Context, id, _ uuid.UUID) (services.SmartRunResponse, error) {
	return m.call(ctx, id)
}

func (m mockSmartRun) Stop(ctx context.Context, id, _ uuid.UUID) (services.SmartRunResponse, error) {
	return m.call(ctx, id)
}

func TestSmartRunHandlers(t *testing.T) {
	id := uuid.New()
	path := "/smart-scan/hosts/" + id.String() + "/run?run_id=" + uuid.NewString()
	for _, tc := range []struct {
		method  string
		success int
	}{
		{http.MethodPost, http.StatusAccepted},
		{http.MethodGet, http.StatusOK},
		{http.MethodDelete, http.StatusOK},
	} {
		t.Run(tc.method, func(t *testing.T) {
			var failure error
			call := func(_ context.Context, got uuid.UUID) (services.SmartRunResponse, error) {
				assert.Equal(t, id, got)
				run := services.SmartRunResponse{ID: uuid.New(), HostID: id, State: "running"}
				run.Stages = []services.SmartRunStage{}
				run.Changes, run.Unchanged = []services.SmartRunChange{}, []services.SmartRunChange{}
				return run, failure
			}
			h := NewSmartRunHandler(mockSmartRun{call}, slog.New(slog.DiscardHandler))
			r := mux.NewRouter()
			r.HandleFunc("/smart-scan/hosts/{id}/run", h.Start).Methods(http.MethodPost)
			r.HandleFunc("/smart-scan/hosts/{id}/run", h.Latest).Methods(http.MethodGet)
			r.HandleFunc("/smart-scan/hosts/{id}/run", h.Stop).Methods(http.MethodDelete)

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, path, nil))
			require.Equal(t, tc.success, w.Code)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			keys := []string{"id", "host_id", "address", "state", "started_at", "finished_at", "reason", "best_answer"}
			for _, key := range keys {
				assert.Contains(t, raw, key)
			}
			for _, key := range []string{"stages", "changes", "unchanged"} {
				assert.Equal(t, []any{}, raw[key])
			}
			w = httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, "/smart-scan/hosts/bad/run", nil))
			require.Equal(t, http.StatusBadRequest, w.Code)

			for _, errorCase := range []struct {
				err  error
				code int
			}{
				{apierrors.ErrNotFoundWithID("host", id.String()), http.StatusNotFound},
				{apierrors.ErrConflictWithReason("host", "already active"), http.StatusConflict},
				{fmt.Errorf("read failed"), http.StatusInternalServerError},
			} {
				failure = errorCase.err
				w = httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(tc.method, path, nil))
				assert.Equal(t, errorCase.code, w.Code)
			}
		})
	}
}

func TestSmartRunLatestWithoutARun(t *testing.T) {
	h := NewSmartRunHandler(mockSmartRun{func(context.Context, uuid.UUID) (services.SmartRunResponse, error) {
		return services.SmartRunResponse{}, db.ErrNoSmartRun
	}}, slog.New(slog.DiscardHandler))
	r := mux.NewRouter()
	r.HandleFunc("/smart-scan/hosts/{id}/run", h.Latest)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/smart-scan/hosts/"+uuid.NewString()+"/run", nil))
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Empty(t, w.Body.String())
}

type storedRuns struct {
	smartRunServicer
	get func(host, run uuid.UUID) (services.SmartRunResponse, error)
}

func (s storedRuns) Get(_ context.Context, host, run uuid.UUID) (services.SmartRunResponse, error) {
	return s.get(host, run)
}

func TestSmartRunGetsTheRunAskedFor(t *testing.T) {
	host, stored := uuid.New(), uuid.New()
	h := NewSmartRunHandler(storedRuns{get: func(gotHost, run uuid.UUID) (services.SmartRunResponse, error) {
		assert.Equal(t, host, gotHost)
		if run != stored {
			return services.SmartRunResponse{}, apierrors.ErrNotFoundWithID("Smart Scan run", run.String())
		}
		return services.SmartRunResponse{ID: run, HostID: host, State: "done"}, nil
	}}, slog.New(slog.DiscardHandler))
	r := mux.NewRouter()
	r.HandleFunc("/smart-scan/hosts/{id}/run", h.Latest)
	for query, code := range map[string]int{
		stored.String(): http.StatusOK, uuid.NewString(): http.StatusNotFound,
		"bad": http.StatusBadRequest, "": http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		path := "/smart-scan/hosts/" + host.String() + "/run?run_id=" + query
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, code, w.Code, query)
		if code == http.StatusOK {
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Equal(t, stored.String(), raw["id"])
			assert.Equal(t, "done", raw["state"])
		}
	}
}

type stoppedRuns struct {
	smartRunServicer
	stop func(host, run uuid.UUID) error
}

func (s stoppedRuns) Stop(_ context.Context, host, run uuid.UUID) (services.SmartRunResponse, error) {
	return services.SmartRunResponse{}, s.stop(host, run)
}

func TestSmartRunStopNeedsTheRunItStops(t *testing.T) {
	host, run, newer := uuid.New(), uuid.New(), uuid.New()
	calls := 0
	h := NewSmartRunHandler(stoppedRuns{stop: func(gotHost, gotRun uuid.UUID) error {
		calls++
		assert.Equal(t, host, gotHost)
		assert.Equal(t, run, gotRun)
		return &services.SmartRunConflictError{Reason: services.SmartRunReplaced, RunID: newer, Message: "It ended."}
	}}, slog.New(slog.DiscardHandler))
	r := mux.NewRouter()
	r.HandleFunc("/smart-scan/hosts/{id}/run", h.Stop)
	request := func(query string) (int, map[string]any) {
		w := httptest.NewRecorder()
		target := "/smart-scan/hosts/" + host.String() + "/run" + query
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, target, nil))
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return w.Code, body
	}

	for _, query := range []string{"", "?run_id=", "?run_id=latest"} {
		code, _ := request(query)
		assert.Equal(t, http.StatusBadRequest, code, query)
	}
	assert.Zero(t, calls)

	code, body := request("?run_id=" + run.String())
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "Conflict", body["error"])
	assert.Equal(t, "It ended.", body["message"])
	assert.Equal(t, "run_replaced", body["reason"])
	assert.Equal(t, newer.String(), body["run_id"])
}

func TestSmartRunStartSaysWhyItWasRefused(t *testing.T) {
	refusal := &services.SmartRunConflictError{Reason: services.SmartRunUnavailable, Message: "This host is down."}
	h := NewSmartRunHandler(mockSmartRun{func(context.Context, uuid.UUID) (services.SmartRunResponse, error) {
		return services.SmartRunResponse{}, fmt.Errorf("start: %w", refusal)
	}}, slog.New(slog.DiscardHandler))
	r := mux.NewRouter()
	r.HandleFunc("/smart-scan/hosts/{id}/run", h.Start)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/smart-scan/hosts/"+uuid.NewString()+"/run", nil))
	require.Equal(t, http.StatusConflict, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "host_unavailable", body["reason"])
	assert.Equal(t, "This host is down.", body["message"])
	assert.NotContains(t, body, "run_id")
}
