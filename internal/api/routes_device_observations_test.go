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

func TestDeviceObservationsRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	id, host, run, observer, network := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	path := "/devices/" + id.String() + "/observations"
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
	mac, cidr, method, response := "00:11:22:33:44:55", "192.0.2.0/24", "ping", "arp-response"
	sighting := db.DeviceObservation{
		HostID: host, ObservedNetworkID: &network, ObservedNetwork: &cidr,
		DiscoveryMethod: &method, DiscoveryResponse: &response,
		HostObservation: db.HostObservation{
			ObservedIP: "192.0.2.12", ObservedMAC: &mac, DeviceIDAtObservation: &id,
			ObservedAt: when, RecordedAt: when.Add(time.Second), ObserverKind: "server",
			ObserverID: observer, ObserverName: "Office", ObservationKind: "discovery", RunID: run, RunAvailable: true,
		},
	}
	sparse := db.DeviceObservation{HostID: uuid.New(), HostObservation: db.HostObservation{
		DeviceIDAtObservation: &id, ObservationKind: "scan", RunID: uuid.New(),
	}}
	svc.EXPECT().GetDeviceObservations(gomock.Any(), id, 2, 2).Return([]db.DeviceObservation{sighting, sparse}, 4, nil)
	raw := get(path+"?page=2&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{"page": 2.0, "page_size": 2.0, "total_items": 4.0, "total_pages": 2.0},
		raw["pagination"])
	rows := raw["data"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, map[string]any{
		"host_id": host.String(), "observed_ip": "192.0.2.12", "observed_mac": mac,
		"device_id_at_observation": id.String(), "observation_kind": "discovery",
		"observed_at": when.Format(time.RFC3339), "recorded_at": when.Add(time.Second).Format(time.RFC3339),
		"observer_id": observer.String(), "observer_name": "Office", "observer_kind": "server",
		"run_id": run.String(), "run_available": true, "observed_network_id": network.String(),
		"observed_network": cidr, "discovery_method": method, "discovery_response": response,
	}, rows[0])
	older := rows[1].(map[string]any)
	assert.Contains(t, older, "observed_mac")
	assert.Nil(t, older["observed_mac"])
	assert.Equal(t, false, older["run_available"])
	for _, key := range []string{"observed_network_id", "observed_network", "discovery_method", "discovery_response"} {
		assert.NotContains(t, older, key)
	}
	svc.EXPECT().GetDeviceObservations(gomock.Any(), id, 0, 100).Return(nil, 0, nil)
	assert.Equal(t, []any{}, get(path+"?page_size=200", http.StatusOK)["data"])
	get("/devices/bad/observations", http.StatusBadRequest)
	get(path+"?page=-1", http.StatusBadRequest)
	get(path+"?page_size=bad", http.StatusBadRequest)
	svc.EXPECT().GetDeviceObservations(gomock.Any(), id, 0, 50).
		Return(nil, 0, apierrors.ErrNotFoundWithID("device", id.String()))
	get(path, http.StatusNotFound)
	svc.EXPECT().GetDeviceObservations(gomock.Any(), id, 0, 50).Return(nil, 0, assert.AnError)
	get(path, http.StatusInternalServerError)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
