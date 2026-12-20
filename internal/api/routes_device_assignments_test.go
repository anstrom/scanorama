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

func TestDeviceAssignmentsRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	id, host, assignment, network := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	path := "/devices/" + id.String() + "/address-assignments"
	get := func(url string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, http.NoBody))
		require.Equal(t, status, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		return raw
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	svc.EXPECT().GetDeviceAssignments(gomock.Any(), id, 2, 2).Return([]db.DeviceAddressAssignment{
		{ID: assignment, HostID: host, IPAddress: "192.0.2.5", RecordedAt: start, LinkedAt: &start,
			FirstObservedAt: &start, LastObservedAt: &start, HostAvailable: true,
			Networks: []db.AssignmentNetwork{{ID: network, Name: "Lab", CIDR: "192.0.2.0/24"}}},
		{ID: uuid.New(), HostID: uuid.New(), IPAddress: "192.0.2.6", RecordedAt: start,
			EndedAt: &end, EndReason: "detached",
			Networks: []db.AssignmentNetwork{}},
	}, 4, nil)
	raw := get(path+"?page=2&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{"page": 2.0, "page_size": 2.0, "total_items": 4.0, "total_pages": 2.0},
		raw["pagination"])
	rows := raw["data"].([]any)
	require.Len(t, rows, 2)
	when := start.Format(time.RFC3339)
	assert.Equal(t, map[string]any{
		"id": assignment.String(), "host_id": host.String(), "ip_address": "192.0.2.5", "host_available": true,
		"linked_at": when, "recorded_at": when, "first_observed_at": when, "last_observed_at": when,
		"networks": []any{map[string]any{"id": network.String(), "name": "Lab", "cidr": "192.0.2.0/24"}},
	}, rows[0])
	past := rows[1].(map[string]any)
	assert.Equal(t, false, past["host_available"])
	assert.Equal(t, "detached", past["end_reason"])
	assert.Equal(t, end.Format(time.RFC3339), past["ended_at"])
	assert.Equal(t, []any{}, past["networks"])
	assert.NotContains(t, past, "linked_at")
	assert.NotContains(t, past, "first_observed_at")
	assert.NotContains(t, past, "last_observed_at")
	svc.EXPECT().GetDeviceAssignments(gomock.Any(), id, 0, 100).Return(nil, 0, nil)
	assert.Equal(t, []any{}, get(path+"?page_size=200", http.StatusOK)["data"])
	get("/devices/bad/address-assignments", http.StatusBadRequest)
	get(path+"?page=-1", http.StatusBadRequest)
	get(path+"?page_size=no", http.StatusBadRequest)
	svc.EXPECT().GetDeviceAssignments(gomock.Any(), id, 0, 50).
		Return(nil, 0, apierrors.ErrNotFoundWithID("device", id.String()))
	get(path, http.StatusNotFound)
	svc.EXPECT().GetDeviceAssignments(gomock.Any(), id, 0, 50).Return(nil, 0, assert.AnError)
	get(path, http.StatusInternalServerError)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
