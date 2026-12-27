package handlers

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/anstrom/scanorama/internal/services"
)

type mockBatchQueuer struct {
	queueBatchFn func(ctx context.Context, f services.BatchFilter) (*services.BatchResult, error)
}

func (m *mockBatchQueuer) QueueBatch(
	ctx context.Context, f services.BatchFilter,
) (*services.BatchResult, error) {
	return m.queueBatchFn(ctx, f)
}

func triggerFiltered(h *HostHandler, query, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/smart-scan/trigger-filtered", h.TriggerFilteredSmartScan).Methods(http.MethodPost)
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost,
		"/api/v1/smart-scan/trigger-filtered"+query, strings.NewReader(body)))
	return w
}

func TestTriggerFilteredSmartScan(t *testing.T) {
	first, second := uuid.New(), uuid.New()
	var got services.BatchFilter
	queuer := &mockBatchQueuer{queueBatchFn: func(
		_ context.Context, f services.BatchFilter,
	) (*services.BatchResult, error) {
		got = f
		return &services.BatchResult{Queued: 2, Details: []services.BatchDetailEntry{}}, nil
	}}

	t.Run("selected hosts", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		w := triggerFiltered(h.WithSmartScanQueuer(queuer), "",
			`{"host_ids":["`+first.String()+`","`+second.String()+`"],"stage":"refresh"}`)

		require.Equal(t, http.StatusAccepted, w.Code)
		assert.Equal(t, services.BatchFilter{
			Stage: "refresh", HostIDs: []uuid.UUID{first, second}, Selected: true, Limit: 2,
		}, got)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.EqualValues(t, 2, raw["queued"])
	})

	t.Run("all matching uses the list filters", func(t *testing.T) {
		h, svc, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), maxBulkHostIDs+1).
			DoAndReturn(func(_ context.Context, f *db.HostFilters, _ int) ([]uuid.UUID, error) {
				assert.Equal(t, "up", f.Status)
				return []uuid.UUID{first}, nil
			})
		w := triggerFiltered(h.WithSmartScanQueuer(queuer), "?status=up", `{"all_matching":true}`)

		require.Equal(t, http.StatusAccepted, w.Code)
		assert.Equal(t, services.BatchFilter{HostIDs: []uuid.UUID{first}, Selected: true, Limit: 1}, got)
	})

	t.Run("nothing matching stays a selection", func(t *testing.T) {
		h, svc, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), gomock.Any()).Return([]uuid.UUID{}, nil)
		w := triggerFiltered(h.WithSmartScanQueuer(queuer), "?status=up", `{"all_matching":true}`)

		require.Equal(t, http.StatusAccepted, w.Code)
		assert.True(t, got.Selected)
		assert.Empty(t, got.HostIDs)
	})
}

func TestTriggerFilteredSmartScan_Errors(t *testing.T) {
	failing := &mockBatchQueuer{queueBatchFn: func(
		context.Context, services.BatchFilter,
	) (*services.BatchResult, error) {
		return nil, errors.New("connection lost")
	}}
	one := `{"host_ids":["` + uuid.NewString() + `"]}`

	for name, tt := range map[string]struct{ query, body string }{
		"no body":              {"", ""},
		"no hosts":             {"", `{}`},
		"bad id":               {"", `{"host_ids":["nope"]}`},
		"both":                 {"", `{"host_ids":["` + uuid.NewString() + `"],"all_matching":true}`},
		"full tcp not offered": {"", `{"host_ids":["` + uuid.NewString() + `"],"stage":"full_tcp"}`},
		"bad filter":           {"?status=bogus", `{"all_matching":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			w := triggerFiltered(h.WithSmartScanQueuer(failing), tt.query, tt.body)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}

	t.Run("too many matching", func(t *testing.T) {
		h, svc, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(make([]uuid.UUID, maxBulkHostIDs+1), nil)
		w := triggerFiltered(h.WithSmartScanQueuer(failing), "", `{"all_matching":true}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("queue failure", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		w := triggerFiltered(h.WithSmartScanQueuer(failing), "", one)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
