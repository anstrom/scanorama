package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestDeviceServiceHistoryRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	id, host, run := uuid.New(), uuid.New(), uuid.New()
	path := "/devices/" + id.String() + "/service-history"
	get := func(url string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, http.NoBody))
		require.Equal(t, status, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		return raw
	}
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	protocol, service, product, version := "tcp", "ssh", "OpenSSH", "9.8"
	row := db.DeviceServiceRecord{
		RecordedDeviceID: id, HostID: host, RunID: run, ObservedIP: "192.0.2.12", ObservedAt: when,
		ObserverKind: "server", ObserverName: "Office", Port: 22, Protocol: &protocol,
		ServiceName: &service, ServiceProduct: &product, ServiceVersion: &version,
	}
	sparse := db.DeviceServiceRecord{HostID: host, RunID: run, Port: 443}
	svc.EXPECT().GetDeviceServiceHistory(gomock.Any(), id, 2, 2).
		Return([]db.DeviceServiceRecord{row, sparse}, 4, nil)
	raw := get(path+"?page=2&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{"page": 2.0, "page_size": 2.0, "total_items": 4.0, "total_pages": 2.0},
		raw["pagination"])
	rows := raw["data"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, map[string]any{
		"recorded_device_id": id.String(),
		"host_id":            host.String(), "observed_ip": "192.0.2.12",
		"run_id": run.String(), "observed_at": when.Format(time.RFC3339),
		"observer_kind": "server", "observer_name": "Office", "port": 22.0,
		"protocol": protocol, "service_name": service, "service_product": product, "service_version": version,
	}, rows[0])
	for _, key := range []string{"protocol", "service_name", "service_product", "service_version"} {
		assert.NotContains(t, rows[1], key)
	}
	svc.EXPECT().GetDeviceServiceHistory(gomock.Any(), id, 0, 100).Return(nil, 0, nil)
	assert.Equal(t, []any{}, get(path+"?page_size=200", http.StatusOK)["data"])
	get("/devices/bad/service-history", http.StatusBadRequest)
	get(path+"?page=-1", http.StatusBadRequest)
	get(path+"?page_size=bad", http.StatusBadRequest)
	svc.EXPECT().GetDeviceServiceHistory(gomock.Any(), id, 0, 50).
		Return(nil, 0, apierrors.ErrNotFoundWithID("device", id.String()))
	get(path, http.StatusNotFound)
	svc.EXPECT().GetDeviceServiceHistory(gomock.Any(), id, 0, 50).Return(nil, 0, assert.AnError)
	get(path, http.StatusInternalServerError)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
