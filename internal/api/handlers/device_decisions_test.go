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
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type decisionService struct {
	DeviceServicer
	get func(context.Context, uuid.UUID, int, int) ([]db.DeviceDecision, int64, error)
}

func (s decisionService) GetDeviceDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.DeviceDecision, int64, error) {
	return s.get(ctx, hostID, offset, limit)
}

func requestDeviceDecisions(t *testing.T, svc decisionService, id, query string, status int) map[string]any {
	t.Helper()
	h := NewDeviceHandler(svc, createTestLogger(), nil)
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/hosts/{id}/device-decisions", h.GetDeviceDecisions).Methods(http.MethodGet)
	w := httptest.NewRecorder()
	path := "/api/v1/hosts/" + id + "/device-decisions" + query
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestDeviceHandler_GetDeviceDecisions(t *testing.T) {
	hostID := uuid.New()
	suggested := time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)
	reason := "Same hostname"
	row := db.DeviceDecision{
		SuggestionID: uuid.New(), Action: "keep_separate", DecidedAt: suggested.Add(time.Minute),
		ObservedIP: "192.0.2.10", DeviceID: uuid.New(), DeviceName: "Studio",
		ConfidenceScore: 42, ConfidenceReason: &reason, SuggestedAt: &suggested, ActorKind: "oidc",
	}
	svc := decisionService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) ([]db.DeviceDecision, int64, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 2, offset)
		assert.Equal(t, 2, limit)
		return []db.DeviceDecision{row}, 3, nil
	}}
	raw := requestDeviceDecisions(t, svc, hostID.String(), "?page=2&page_size=2", http.StatusOK)

	// The complete wire shape includes only the authentication kind for the reviewer.
	assert.Equal(t, map[string]any{
		"data": []any{map[string]any{
			"suggestion_id": row.SuggestionID.String(), "action": "keep_separate",
			"decided_at": "2026-03-02T01:01:00Z", "observed_ip": "192.0.2.10",
			"device_id": row.DeviceID.String(), "device_name": "Studio", "confidence_score": 42.0,
			"confidence_reason": reason, "suggested_at": "2026-03-02T01:00:00Z", "actor_kind": "oidc",
		}},
		"pagination": map[string]any{"page": 2.0, "page_size": 2.0, "total_items": 3.0, "total_pages": 2.0},
	}, raw)
}

func TestDeviceHandler_GetDeviceDecisions_Empty(t *testing.T) {
	svc := decisionService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) ([]db.DeviceDecision, int64, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return nil, 0, nil
	}}
	raw := requestDeviceDecisions(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, []any{}, raw["data"])
	assert.Equal(t, map[string]any{
		"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0,
	}, raw["pagination"])
}

func TestDeviceHandler_GetDeviceDecisions_Errors(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		name, id, query string
		err             error
		status          int
	}{
		{"invalid host", "invalid", "", nil, http.StatusBadRequest},
		{"invalid page", id, "?page=invalid", nil, http.StatusBadRequest},
		{"negative page size", id, "?page_size=-1", nil, http.StatusBadRequest},
		{"missing host", id, "", apierrors.ErrNotFoundWithID("host", id), http.StatusNotFound},
		{"internal error", id, "", fmt.Errorf("database unavailable"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := decisionService{get: func(
				context.Context, uuid.UUID, int, int,
			) ([]db.DeviceDecision, int64, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, 0, tc.err
			}}
			raw := requestDeviceDecisions(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
