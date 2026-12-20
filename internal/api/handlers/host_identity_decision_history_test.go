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

type identityDecisionHistoryService struct {
	nilHostServicer
	get func(context.Context, uuid.UUID, int, int) ([]db.HostIdentityDecisionRecord, int64, error)
}

func (s identityDecisionHistoryService) GetHostIdentityDecisions(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.HostIdentityDecisionRecord, int64, error) {
	return s.get(ctx, id, offset, limit)
}

func requestIdentityDecisions(t *testing.T, svc HostServicer, id, query string, status int) map[string]any {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/identity-decisions", h.GetHostIdentityDecisions)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id+"/identity-decisions"+query, http.NoBody)
	router.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestHostHandler_GetHostIdentityDecisions(t *testing.T) {
	hostID, otherID, newID, oldID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	deviceID := uuid.New()
	deviceName := "Desk"
	decided := time.Date(2026, 9, 15, 10, 30, 0, 0, time.UTC)
	superseded := decided.Add(time.Hour)
	latest := db.HostIdentityDecisionRecord{
		ID: newID, Action: "merge", ActorKind: "api_key", DecidedAt: superseded,
		CreatedDevice: false, ResultDeviceID: &deviceID, ResultDeviceName: &deviceName,
		Selected: db.HostIdentityAddress{
			HostID: hostID, IPAddress: "192.0.2.7", DeviceID: &deviceID, DeviceName: &deviceName,
		},
		Other:  db.HostIdentityAddress{HostID: otherID, IPAddress: "192.0.2.8"},
		Shared: []db.HostIdentityEvidence{{Kind: "name", Values: []string{"desk.local"}}},
		Differences: []db.HostIdentityEvidence{{
			Kind: "mac", Values: []string{"02:00:00:00:00:01"}, OtherValues: []string{"02:00:00:00:00:02"},
		}},
	}
	older := db.HostIdentityDecisionRecord{
		ID: oldID, Action: "keep_separate", ActorKind: "oidc", DecidedAt: decided, SupersededAt: &superseded,
		Selected:    db.HostIdentityAddress{HostID: hostID, IPAddress: "192.0.2.7"},
		Other:       db.HostIdentityAddress{HostID: otherID, IPAddress: "192.0.2.8"},
		Shared:      []db.HostIdentityEvidence{},
		Differences: []db.HostIdentityEvidence{},
	}
	svc := identityDecisionHistoryService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) ([]db.HostIdentityDecisionRecord, int64, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 4, offset)
		assert.Equal(t, 2, limit)
		return []db.HostIdentityDecisionRecord{latest, older}, 6, nil
	}}
	raw := requestIdentityDecisions(t, svc, hostID.String(), "?page=3&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{
		"page": 3.0, "page_size": 2.0, "total_items": 6.0, "total_pages": 3.0,
	}, raw["pagination"])
	data, ok := raw["data"].([]any)
	require.True(t, ok)
	require.Len(t, data, 2)

	first, ok := data[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, newID.String(), first["id"])
	assert.Equal(t, "merge", first["action"])
	assert.Equal(t, "api_key", first["actor_kind"])
	assert.Equal(t, "2026-09-15T11:30:00Z", first["decided_at"])
	assert.NotContains(t, first, "superseded_at")
	assert.Equal(t, false, first["created_device"])
	assert.Equal(t, deviceID.String(), first["result_device_id"])
	assert.Equal(t, deviceName, first["result_device_name"])
	assert.Equal(t, map[string]any{
		"host_id": hostID.String(), "ip_address": "192.0.2.7",
		"device_id": deviceID.String(), "device_name": deviceName,
	}, first["selected"])
	other, ok := first["other"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, otherID.String(), other["host_id"])
	assert.Equal(t, "192.0.2.8", other["ip_address"])
	assert.NotContains(t, other, "device_id")
	assert.Equal(t, []any{map[string]any{"kind": "name", "values": []any{"desk.local"}}}, first["shared"])
	assert.Equal(t, []any{map[string]any{
		"kind": "mac", "values": []any{"02:00:00:00:00:01"}, "other_values": []any{"02:00:00:00:00:02"},
	}}, first["differences"])
	for _, key := range []string{"api_key_id", "oidc_issuer", "oidc_subject", "basis_version", "evidence_keys"} {
		assert.NotContains(t, first, key)
	}

	second, ok := data[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "keep_separate", second["action"])
	assert.Equal(t, "2026-09-15T11:30:00Z", second["superseded_at"])
	assert.Equal(t, false, second["created_device"])
	assert.NotContains(t, second, "result_device_id")
	assert.Equal(t, []any{}, second["shared"])
	assert.Equal(t, []any{}, second["differences"])
}

// A known host without decisions is an empty page, not a missing host.
func TestHostHandler_GetHostIdentityDecisions_Empty(t *testing.T) {
	svc := identityDecisionHistoryService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) ([]db.HostIdentityDecisionRecord, int64, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return nil, 0, nil
	}}
	raw := requestIdentityDecisions(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, map[string]any{
		"data":       []any{},
		"pagination": map[string]any{"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0},
	}, raw)
}

func TestHostHandler_GetHostIdentityDecisions_Errors(t *testing.T) {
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
			svc := identityDecisionHistoryService{get: func(
				context.Context, uuid.UUID, int, int,
			) ([]db.HostIdentityDecisionRecord, int64, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, 0, tc.err
			}}
			raw := requestIdentityDecisions(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
