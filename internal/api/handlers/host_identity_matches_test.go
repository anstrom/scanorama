package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

type identityMatchService struct {
	nilHostServicer
	get func(context.Context, uuid.UUID, int, int) ([]db.HostIdentityMatch, int64, error)
}

func (s identityMatchService) GetHostIdentityMatches(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.HostIdentityMatch, int64, error) {
	return s.get(ctx, id, offset, limit)
}

func requestIdentityMatches(t *testing.T, svc HostServicer, id, query string, status int) map[string]any {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/identity-matches", h.GetHostIdentityMatches)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id+"/identity-matches"+query, http.NoBody)
	router.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestHostHandler_GetHostIdentityMatches(t *testing.T) {
	hostID, otherID, deviceID, selectedDeviceID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	hostname, deviceName, selectedDeviceName := "desk.local", "Office", "Desk"
	version := strings.Repeat("ab", 32)
	first := time.Date(2026, 9, 15, 10, 30, 0, 0, time.UTC)
	last := first.Add(time.Hour)
	match := db.HostIdentityMatch{
		EvidenceVersion: version, SelectedIPAddress: "192.0.2.7",
		SelectedDeviceID: &selectedDeviceID, SelectedDeviceName: &selectedDeviceName,
		HostID: otherID, IPAddress: "192.0.2.8", Hostname: &hostname,
		DeviceID: &deviceID, DeviceName: &deviceName, FirstSeen: &first, LastSeen: &last,
		Shared: []db.HostIdentityEvidence{{Kind: "name", Values: []string{hostname}}},
		Differences: []db.HostIdentityEvidence{{
			Kind: "mac", Values: []string{"02:00:00:00:00:01"}, OtherValues: []string{"02:00:00:00:00:02"},
		}},
	}
	svc := identityMatchService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) ([]db.HostIdentityMatch, int64, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 4, offset)
		assert.Equal(t, 2, limit)
		return []db.HostIdentityMatch{match}, 5, nil
	}}
	raw := requestIdentityMatches(t, svc, hostID.String(), "?page=3&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{
		"page": 3.0, "page_size": 2.0, "total_items": 5.0, "total_pages": 3.0,
	}, raw["pagination"])
	assert.Equal(t, []any{map[string]any{
		"evidence_version": version, "selected_ip_address": "192.0.2.7",
		"selected_device_id": selectedDeviceID.String(), "selected_device_name": selectedDeviceName,
		"host_id": otherID.String(), "ip_address": "192.0.2.8", "hostname": hostname,
		"device_id": deviceID.String(), "device_name": deviceName,
		"first_seen": "2026-09-15T10:30:00Z", "last_seen": "2026-09-15T11:30:00Z",
		"shared": []any{map[string]any{"kind": "name", "values": []any{hostname}}},
		"differences": []any{map[string]any{
			"kind": "mac", "values": []any{"02:00:00:00:00:01"}, "other_values": []any{"02:00:00:00:00:02"},
		}},
	}}, raw["data"])
}

func TestHostHandler_GetHostIdentityMatches_Empty(t *testing.T) {
	svc := identityMatchService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) ([]db.HostIdentityMatch, int64, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return nil, 0, nil
	}}
	raw := requestIdentityMatches(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, map[string]any{
		"data":       []any{},
		"pagination": map[string]any{"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0},
	}, raw)
}

func TestHostHandler_GetHostIdentityMatches_Errors(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		name, id, query string
		err             error
		status          int
	}{
		{"invalid host", "bad", "", nil, http.StatusBadRequest},
		{"invalid page", id, "?page=bad", nil, http.StatusBadRequest},
		{"negative page size", id, "?page_size=-1", nil, http.StatusBadRequest},
		{"missing host", id, "", apierrors.ErrNotFoundWithID("host", id), http.StatusNotFound},
		{"database failure", id, "", fmt.Errorf("query failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := identityMatchService{get: func(
				context.Context, uuid.UUID, int, int,
			) ([]db.HostIdentityMatch, int64, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, 0, tc.err
			}}
			raw := requestIdentityMatches(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
