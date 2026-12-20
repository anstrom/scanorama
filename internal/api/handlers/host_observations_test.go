package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

type observationService struct {
	nilHostServicer
	get func(context.Context, uuid.UUID, int, int) (*db.HostObservationHistory, error)
}

func (s observationService) GetHostObservations(
	ctx context.Context, id uuid.UUID, offset, limit int,
) (*db.HostObservationHistory, error) {
	return s.get(ctx, id, offset, limit)
}

func getObservations(t *testing.T, svc HostServicer, id, query string, status int) map[string]any {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/observations", h.GetHostObservations)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id+"/observations"+query, nil))
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestHostHandler_GetHostObservations(t *testing.T) {
	hostID, deviceID := uuid.New(), uuid.New()
	mac := "02:00:00:00:00:ab"
	observed := time.Date(2026, 9, 15, 10, 30, 0, 0, time.UTC)
	row := db.HostObservation{
		ObserverID: uuid.New(), ObserverKind: "agent", ObserverName: "Branch office",
		ObservedAt: observed, RecordedAt: observed.Add(time.Minute),
		ObservationKind: "scan", RunID: uuid.New(), RunAvailable: false,
		ObservedIP: "192.0.2.5", ObservedMAC: &mac, DeviceIDAtObservation: &deviceID,
	}
	first := db.HostObservation{RunID: uuid.New(), ObservationKind: "discovery"}
	last := db.HostObservation{RunID: uuid.New(), ObservationKind: "scan", ObservedMAC: &mac}
	enriched := db.HostObservation{RunID: uuid.New(), ObservationKind: "enrichment", ObserverName: "Branch",
		ObservedAt: observed.Add(-time.Hour), ObservedMAC: &mac}
	svc := observationService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) (*db.HostObservationHistory, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 1, offset)
		assert.Equal(t, 1, limit)
		return &db.HostObservationHistory{
			Data: []db.HostObservation{row}, Total: 4, FirstDiscoveredBy: &first,
			LastObservedBy: &last, LastEnrichedBy: &enriched,
		}, nil
	}}
	raw := getObservations(t, svc, hostID.String(), "?page=2&page_size=1", http.StatusOK)
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 1.0, "total_items": 4.0, "total_pages": 4.0,
	}, raw["pagination"])
	assert.Equal(t, []any{map[string]any{
		"observer_id": row.ObserverID.String(), "observer_kind": "agent", "observer_name": "Branch office",
		"observed_at": "2026-09-15T10:30:00Z", "recorded_at": "2026-09-15T10:31:00Z",
		"observation_kind": "scan", "run_id": row.RunID.String(), "run_available": false,
		"observed_ip": "192.0.2.5", "observed_mac": mac, "device_id_at_observation": deviceID.String(),
	}}, raw["data"])
	discovery, ok := raw["first_discovered_by"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, first.RunID.String(), discovery["run_id"])
	assert.Contains(t, discovery, "observed_mac")
	assert.Nil(t, discovery["observed_mac"])
	latest, ok := raw["last_observed_by"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, last.RunID.String(), latest["run_id"])
	assert.Equal(t, mac, latest["observed_mac"])
	assert.Contains(t, latest, "device_id_at_observation")
	assert.Nil(t, latest["device_id_at_observation"])
	enrichment, ok := raw["last_enriched_by"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, enriched.RunID.String(), enrichment["run_id"])
	assert.Equal(t, "Branch", enrichment["observer_name"])
	assert.Equal(t, "enrichment", enrichment["observation_kind"])
	assert.Equal(t, "2026-09-15T09:30:00Z", enrichment["observed_at"])
	assert.Equal(t, mac, enrichment["observed_mac"])
}

func TestHostHandler_GetHostObservations_Empty(t *testing.T) {
	svc := observationService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) (*db.HostObservationHistory, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return &db.HostObservationHistory{}, nil
	}}
	raw := getObservations(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, map[string]any{
		"data": []any{}, "first_discovered_by": nil, "last_observed_by": nil, "last_enriched_by": nil,
		"pagination": map[string]any{"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0},
	}, raw)
}

func TestHostHandler_GetHostObservations_Errors(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		name, id, query string
		err             error
		status          int
	}{
		{"invalid ID", "bad", "", nil, http.StatusBadRequest},
		{"invalid page", id, "?page=bad", nil, http.StatusBadRequest},
		{"negative page size", id, "?page_size=-1", nil, http.StatusBadRequest},
		{"missing host", id, "", apierrors.NewScanError(apierrors.CodeNotFound, "missing host"), http.StatusNotFound},
		{"database failure", id, "", fmt.Errorf("query failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := observationService{get: func(
				context.Context, uuid.UUID, int, int,
			) (*db.HostObservationHistory, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, tc.err
			}}
			raw := getObservations(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
