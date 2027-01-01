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

func (m mockSmartRun) Stop(ctx context.Context, id uuid.UUID) (services.SmartRunResponse, error) {
	return m.call(ctx, id)
}

func TestSmartRunHandlers(t *testing.T) {
	id := uuid.New()
	path := "/smart-scan/hosts/" + id.String() + "/run"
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
			keys := []string{"id", "host_id", "state", "started_at", "finished_at", "reason", "best_answer"}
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
