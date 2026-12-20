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

type addressCandidateService struct {
	nilHostServicer
	get func(context.Context, uuid.UUID, int, int) ([]db.HostAddressCandidate, int64, error)
}

func (s addressCandidateService) GetHostAddressCandidates(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.HostAddressCandidate, int64, error) {
	return s.get(ctx, id, offset, limit)
}

func requestAddressCandidates(t *testing.T, svc HostServicer, id, query string, status int) map[string]any {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/address-candidates", h.GetHostAddressCandidates)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id+"/address-candidates"+query, http.NoBody)
	router.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestHostHandler_GetHostAddressCandidates(t *testing.T) {
	hostID, candidateID, changedID, deviceID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	firstRun, latestRun, agentID, scannerID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	firstAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	latestAt := firstAt.Add(26 * time.Hour)
	first := db.HostAddressReport{
		ObservationKind: "discovery", RunID: firstRun,
		ObserverKind: "agent", ObserverID: agentID, ObserverName: "Branch agent", ObservedAt: firstAt,
	}
	latest := db.HostAddressReport{
		ObservationKind: "scan", RunID: latestRun,
		ObserverKind: "server", ObserverID: scannerID, ObserverName: "Primary", ObservedAt: latestAt,
	}
	accepted := db.HostAddressReport{
		ObservationKind: "enrichment", RunID: uuid.New(),
		ObserverKind: "agent", ObserverID: agentID, ObserverName: "Site", ObservedAt: firstAt.Add(-time.Hour),
	}
	pending := db.HostAddressCandidate{
		ID: candidateID, IPAddress: "192.0.2.7",
		IncumbentMAC: "02:00:00:00:00:01", CandidateMAC: "02:00:00:00:00:02",
		IncumbentDeviceID: &deviceID, ReportCount: 3, FirstReport: first, LatestReport: latest,
		IncumbentFirstReport: &accepted, IncumbentLatestReport: &accepted,
		EvidenceVersion: testEvidenceVersion, MergeAvailable: true,
		IncumbentVendor: "Old Vendor", MergeVendor: "New Vendor",
		ReplaceAvailable: true, ReplaceVendor: "Candidate Vendor",
	}
	// The accepted MAC moved on after this candidate was recorded, so its
	// incumbent is stale but kept for review rather than dropped.
	superseded := db.HostAddressCandidate{
		ID: changedID, IPAddress: "192.0.2.7",
		IncumbentMAC: "02:00:00:00:00:09", CandidateMAC: "02:00:00:00:00:03",
		IncumbentChanged: true, ReportCount: 1, FirstReport: first, LatestReport: first,
	}
	svc := addressCandidateService{get: func(
		_ context.Context, id uuid.UUID, offset, limit int,
	) ([]db.HostAddressCandidate, int64, error) {
		assert.Equal(t, hostID, id)
		assert.Equal(t, 2, offset)
		assert.Equal(t, 2, limit)
		return []db.HostAddressCandidate{pending, superseded}, 5, nil
	}}
	raw := requestAddressCandidates(t, svc, hostID.String(), "?page=2&page_size=2", http.StatusOK)
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 2.0, "total_items": 5.0, "total_pages": 3.0,
	}, raw["pagination"])
	data, ok := raw["data"].([]any)
	require.True(t, ok)
	require.Len(t, data, 2)

	got, ok := data[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, candidateID.String(), got["id"])
	assert.Equal(t, "192.0.2.7", got["ip_address"])
	assert.Equal(t, "02:00:00:00:00:01", got["incumbent_mac"])
	assert.Equal(t, "02:00:00:00:00:02", got["candidate_mac"])
	assert.Equal(t, deviceID.String(), got["incumbent_device_id"])
	assert.Equal(t, false, got["incumbent_changed"])
	assert.Equal(t, 3.0, got["report_count"])
	assert.Equal(t, testEvidenceVersion, got["evidence_version"])
	assert.Equal(t, true, got["merge_available"])
	assert.Equal(t, "Old Vendor", got["incumbent_vendor"])
	assert.Equal(t, "New Vendor", got["merge_vendor"])
	assert.Equal(t, true, got["replace_available"])
	assert.Equal(t, "Candidate Vendor", got["replace_vendor"])
	assert.Equal(t, map[string]any{
		"observation_kind": "discovery", "run_id": firstRun.String(),
		"observer_kind": "agent", "observer_id": agentID.String(), "observer_name": "Branch agent",
		"observed_at": "2026-12-01T08:00:00Z",
	}, got["first_report"])
	assert.Equal(t, map[string]any{
		"observation_kind": "scan", "run_id": latestRun.String(),
		"observer_kind": "server", "observer_id": scannerID.String(), "observer_name": "Primary",
		"observed_at": "2026-12-02T10:00:00Z",
	}, got["latest_report"])

	assert.Equal(t, map[string]any{
		"observation_kind": "enrichment", "run_id": accepted.RunID.String(),
		"observer_kind": "agent", "observer_id": agentID.String(), "observer_name": "Site",
		"observed_at": "2026-12-01T07:00:00Z",
	}, got["incumbent_first_report"])
	assert.Equal(t, got["incumbent_first_report"], got["incumbent_latest_report"])

	stale, ok := data[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, changedID.String(), stale["id"])
	assert.Equal(t, true, stale["incumbent_changed"])
	assert.NotContains(t, stale, "incumbent_device_id")
	assert.NotContains(t, stale, "incumbent_first_report")
	assert.NotContains(t, stale, "incumbent_latest_report")
	assert.Equal(t, 1.0, stale["report_count"])
	// An outdated conflict has no evidence version and cannot be decided.
	assert.NotContains(t, stale, "evidence_version")
	// merge_available and replace_available are always present; unknown vendors are omitted.
	assert.Equal(t, false, stale["merge_available"])
	assert.Equal(t, false, stale["replace_available"])
	assert.NotContains(t, stale, "incumbent_vendor")
	assert.NotContains(t, stale, "merge_vendor")
	assert.NotContains(t, stale, "replace_vendor")
}

// A known host without candidates, including a retired one, is an empty page, not a missing host.
func TestHostHandler_GetHostAddressCandidates_Empty(t *testing.T) {
	svc := addressCandidateService{get: func(
		_ context.Context, _ uuid.UUID, offset, limit int,
	) ([]db.HostAddressCandidate, int64, error) {
		assert.Zero(t, offset)
		assert.Equal(t, 50, limit)
		return nil, 0, nil
	}}
	raw := requestAddressCandidates(t, svc, uuid.NewString(), "", http.StatusOK)
	assert.Equal(t, map[string]any{
		"data":       []any{},
		"pagination": map[string]any{"page": 1.0, "page_size": 50.0, "total_items": 0.0, "total_pages": 0.0},
	}, raw)
}

func TestHostHandler_GetHostAddressCandidates_Errors(t *testing.T) {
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
			svc := addressCandidateService{get: func(
				context.Context, uuid.UUID, int, int,
			) ([]db.HostAddressCandidate, int64, error) {
				require.NotNil(t, tc.err, "invalid requests must not reach the service")
				return nil, 0, tc.err
			}}
			raw := requestAddressCandidates(t, svc, tc.id, tc.query, tc.status)
			assert.Equal(t, http.StatusText(tc.status), raw["error"])
		})
	}
}
