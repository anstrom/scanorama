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

type addressDecisionHistoryService struct {
	nilHostServicer
	get func(context.Context, uuid.UUID, int, int) ([]db.HostAddressDecisionRecord, int64, error)
}

func (s addressDecisionHistoryService) GetHostAddressDecisions(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.HostAddressDecisionRecord, int64, error) {
	return s.get(ctx, id, offset, limit)
}

func requestAddressDecisions(t *testing.T, svc HostServicer, id, query string, status int) map[string]any {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/address-decisions", h.GetHostAddressDecisions)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id+"/address-decisions"+query, http.NoBody)
	router.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestHostHandler_GetHostAddressDecisions(t *testing.T) {
	hostID, newCandidate, oldCandidate, deviceID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	replacedCandidate, replacement := uuid.New(), uuid.New()
	runID, observerID := uuid.New(), uuid.New()
	observed := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	decided := observed.Add(2 * time.Hour)
	latest := db.HostAddressDecisionRecord{
		CandidateID: newCandidate, IPAddress: "192.0.2.7", IncumbentDeviceID: &deviceID,
		Action: "keep_separate", IncumbentMAC: "02:00:00:00:00:01", CandidateMAC: "02:00:00:00:00:02",
		Report: db.HostAddressReport{
			ObservationKind: "scan", RunID: runID,
			ObserverKind: "agent", ObserverID: observerID, ObserverName: "Branch agent", ObservedAt: observed,
		},
		ActorKind: "api_key", DecidedAt: decided,
	}
	// An older snapshot without MACs or a device link keeps those keys absent.
	older := db.HostAddressDecisionRecord{
		CandidateID: oldCandidate, IPAddress: "192.0.2.7", Action: "keep_separate",
		Report: db.HostAddressReport{
			ObservationKind: "discovery", RunID: runID,
			ObserverKind: "server", ObserverID: observerID, ObserverName: "Primary", ObservedAt: observed,
		},
		ActorKind: "oidc", DecidedAt: observed.Add(time.Hour),
	}
	// A replace snapshot names the host it created.
	replaced := db.HostAddressDecisionRecord{
		CandidateID: replacedCandidate, IPAddress: "192.0.2.7", Action: "replace",
		IncumbentMAC: "02:00:00:00:00:02", CandidateMAC: "02:00:00:00:00:03", ReplacementHostID: &replacement,
		Report: db.HostAddressReport{
			ObservationKind: "scan", RunID: runID,
			ObserverKind: "server", ObserverID: observerID, ObserverName: "Primary", ObservedAt: observed,
		},
		ActorKind: "oidc", DecidedAt: decided.Add(time.Hour),
	}
	svc := addressDecisionHistoryService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) ([]db.HostAddressDecisionRecord, int64, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 4, offset)
		assert.Equal(t, 2, limit)
		return []db.HostAddressDecisionRecord{replaced, latest, older}, 6, nil
	}}
	raw := requestAddressDecisions(t, svc, hostID.String(), "?page=3&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{
		"page": 3.0, "page_size": 2.0, "total_items": 6.0, "total_pages": 3.0,
	}, raw["pagination"])
	data, ok := raw["data"].([]any)
	require.True(t, ok)
	require.Len(t, data, 3)

	replacedRaw, ok := data[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "replace", replacedRaw["action"])
	assert.Equal(t, replacement.String(), replacedRaw["replacement_host_id"])
	assert.Equal(t, "02:00:00:00:00:03", replacedRaw["candidate_mac"])

	first, ok := data[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{
		"candidate_id": newCandidate.String(), "ip_address": "192.0.2.7",
		"incumbent_device_id": deviceID.String(), "action": "keep_separate",
		"incumbent_mac": "02:00:00:00:00:01", "candidate_mac": "02:00:00:00:00:02",
		"report": map[string]any{
			"observation_kind": "scan", "run_id": runID.String(),
			"observer_kind": "agent", "observer_id": observerID.String(),
			"observer_name": "Branch agent", "observed_at": "2026-12-01T08:00:00Z",
		},
		"actor_kind": "api_key", "decided_at": "2026-12-01T10:00:00Z",
	}, first, "exact keys: no actor identifiers or evidence keys leak")

	second, ok := data[2].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, oldCandidate.String(), second["candidate_id"])
	assert.Equal(t, "oidc", second["actor_kind"])
	assert.Equal(t, "2026-12-01T09:00:00Z", second["decided_at"])
	for _, key := range []string{"incumbent_mac", "candidate_mac", "incumbent_device_id", "replacement_host_id"} {
		assert.NotContains(t, second, key)
	}
	report, ok := second["report"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "discovery", report["observation_kind"])
	assert.Equal(t, "Primary", report["observer_name"])
}

// A known host without decisions is an empty page, not a missing host.
func TestHostHandler_GetHostAddressDecisions_Empty(t *testing.T) {
	svc := addressDecisionHistoryService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) ([]db.HostAddressDecisionRecord, int64, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return nil, 0, nil
	}}
	raw := requestAddressDecisions(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, map[string]any{
		"data":       []any{},
		"pagination": map[string]any{"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0},
	}, raw)
}

func TestHostHandler_GetHostAddressDecisions_Errors(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		name, id, query string
		err             error
		status          int
	}{
		{"invalid host", "bad", "", nil, http.StatusBadRequest},
		{"invalid page", id, "?page=bad", nil, http.StatusBadRequest},
		{"negative page size", id, "?page_size=-1", nil, http.StatusBadRequest},
		{"unknown host", id, "", apierrors.ErrNotFoundWithID("host", id), http.StatusNotFound},
		{"database failure", id, "", fmt.Errorf("query failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := addressDecisionHistoryService{get: func(
				context.Context, uuid.UUID, int, int,
			) ([]db.HostAddressDecisionRecord, int64, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, 0, tc.err
			}}
			raw := requestAddressDecisions(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
