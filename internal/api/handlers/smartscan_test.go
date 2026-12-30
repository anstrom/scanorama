package handlers

import (
	"bytes"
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

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// ── mock ──────────────────────────────────────────────────────────────────────

type mockSmartScanServicer struct {
	getSuggestionsFn            func(ctx context.Context, networkCIDR string) (*services.SuggestionSummary, error)
	getProfileRecommendationsFn func(ctx context.Context) ([]services.ProfileRecommendation, error)
	evaluateHostByIDFn          func(ctx context.Context, id uuid.UUID) (*services.ScanStage, error)
	skipReason                  string
	queueSmartScanFn            func(ctx context.Context, id uuid.UUID) (uuid.UUID, error)
	queueIdentityEnrichmentFn   func(ctx context.Context, id uuid.UUID) (uuid.UUID, error)
	queueBatchFn                func(ctx context.Context, f services.BatchFilter) (*services.BatchResult, error)
}

func (m *mockSmartScanServicer) GetSuggestions(
	ctx context.Context, networkCIDR string,
) (*services.SuggestionSummary, error) {
	return m.getSuggestionsFn(ctx, networkCIDR)
}

func (m *mockSmartScanServicer) GetProfileRecommendations(
	ctx context.Context,
) ([]services.ProfileRecommendation, error) {
	if m.getProfileRecommendationsFn != nil {
		return m.getProfileRecommendationsFn(ctx)
	}
	return []services.ProfileRecommendation{}, nil
}

func (m *mockSmartScanServicer) EvaluateHostByID(ctx context.Context, id uuid.UUID) (*services.ScanStage, error) {
	return m.evaluateHostByIDFn(ctx, id)
}

func (m *mockSmartScanServicer) QueueSmartScan(ctx context.Context, id uuid.UUID) (uuid.UUID, string, error) {
	scan, err := m.queueSmartScanFn(ctx, id)
	return scan, m.skipReason, err
}

func (m *mockSmartScanServicer) QueueIdentityEnrichment(
	ctx context.Context, id uuid.UUID,
) (uuid.UUID, error) {
	if m.queueIdentityEnrichmentFn == nil {
		return uuid.Nil, nil
	}
	return m.queueIdentityEnrichmentFn(ctx, id)
}

func (m *mockSmartScanServicer) QueueBatch(
	ctx context.Context, f services.BatchFilter,
) (*services.BatchResult, error) {
	return m.queueBatchFn(ctx, f)
}

// ── helpers ───────────────────────────────────────────────────────────────────

func newSmartScanHandler(svc smartScanServicer) *SmartScanHandler {
	return &SmartScanHandler{service: svc, logger: createTestLogger()}
}

// routeSmartScan wires the handler into a mux with the same path patterns
// used in routes.go and returns a recorder for the given request.
func routeSmartScan(h *SmartScanHandler, method, path string, body []byte) *httptest.ResponseRecorder {
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/smart-scan/suggestions", h.GetSuggestions).Methods("GET")
	r.HandleFunc("/api/v1/smart-scan/profile-recommendations", h.GetProfileRecommendations).Methods("GET")
	r.HandleFunc("/api/v1/smart-scan/hosts/{id}/stage", h.EvaluateHost).Methods("GET")
	r.HandleFunc("/api/v1/smart-scan/hosts/{id}/trigger", h.TriggerHost).Methods("POST")
	r.HandleFunc("/api/v1/smart-scan/hosts/{id}/refresh-identity", h.RefreshIdentity).Methods("POST")
	r.HandleFunc("/api/v1/smart-scan/trigger-batch", h.TriggerBatch).Methods("POST")

	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// ── GetSuggestions ────────────────────────────────────────────────────────────

func TestSmartScan_GetSuggestions_ReturnsNonNegativeCounts(t *testing.T) {
	svc := &mockSmartScanServicer{
		getSuggestionsFn: func(_ context.Context, _ string) (*services.SuggestionSummary, error) {
			return &services.SuggestionSummary{
				NoOSInfo:    services.SuggestionGroup{Count: 3, Action: "os_detection"},
				NoPorts:     services.SuggestionGroup{Count: 1, Action: "port_expansion"},
				NoServices:  services.SuggestionGroup{Count: 5, Action: "service_scan"},
				Stale:       services.SuggestionGroup{Count: 2, Action: "refresh"},
				WellKnown:   services.SuggestionGroup{Count: 10, Action: "skip"},
				TotalHosts:  21,
				GeneratedAt: time.Now(),
			}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET", "/api/v1/smart-scan/suggestions", nil)
	require.Equal(t, http.StatusOK, w.Code)

	var body services.SuggestionSummary
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.GreaterOrEqual(t, body.NoOSInfo.Count, 0)
	assert.GreaterOrEqual(t, body.NoPorts.Count, 0)
	assert.GreaterOrEqual(t, body.NoServices.Count, 0)
	assert.GreaterOrEqual(t, body.Stale.Count, 0)
	assert.GreaterOrEqual(t, body.WellKnown.Count, 0)
	assert.Equal(t, 21, body.TotalHosts)
}

func TestSmartScan_GetSuggestions_ServiceError_Returns500(t *testing.T) {
	svc := &mockSmartScanServicer{
		getSuggestionsFn: func(_ context.Context, _ string) (*services.SuggestionSummary, error) {
			return nil, apierrors.NewScanError(apierrors.CodeUnknown, "db unavailable")
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET", "/api/v1/smart-scan/suggestions", nil)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestSmartScan_GetSuggestions_NetworkCIDRFilter(t *testing.T) {
	var gotCIDR string
	svc := &mockSmartScanServicer{
		getSuggestionsFn: func(_ context.Context, cidr string) (*services.SuggestionSummary, error) {
			gotCIDR = cidr
			return &services.SuggestionSummary{TotalHosts: 4}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET",
		"/api/v1/smart-scan/suggestions?network_cidr=192.168.1.0/24", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "192.168.1.0/24", gotCIDR)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.EqualValues(t, 4, raw["total_hosts"])

	w = routeSmartScan(newSmartScanHandler(svc), "GET",
		"/api/v1/smart-scan/suggestions?network_cidr=10.0.0.5", nil)
	require.Equal(t, http.StatusOK, w.Code, "a bare IP is accepted")
	assert.Equal(t, "10.0.0.5", gotCIDR)
}

func TestSmartScan_GetSuggestions_InvalidNetworkCIDR_Returns400(t *testing.T) {
	svc := &mockSmartScanServicer{
		getSuggestionsFn: func(_ context.Context, _ string) (*services.SuggestionSummary, error) {
			t.Fatal("service must not be called for an invalid CIDR")
			return nil, nil
		},
	}
	w := routeSmartScan(newSmartScanHandler(svc), "GET",
		"/api/v1/smart-scan/suggestions?network_cidr=not-a-cidr", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── EvaluateHost (GET /stage) ─────────────────────────────────────────────────

func TestSmartScan_EvaluateHost_ReturnsValidStage(t *testing.T) {
	hostID := uuid.New()
	svc := &mockSmartScanServicer{
		evaluateHostByIDFn: func(_ context.Context, id uuid.UUID) (*services.ScanStage, error) {
			assert.Equal(t, hostID, id)
			return &services.ScanStage{
				Stage:    "os_detection",
				ScanType: "syn",
				Ports:    "22,80,443",
				Reason:   "no OS information",
			}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET",
		"/api/v1/smart-scan/hosts/"+hostID.String()+"/stage", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Decode into a raw map so we assert on the actual JSON key names, not Go
	// field names. Decoding into services.ScanStage would mask missing json tags
	// because Go's decoder maps PascalCase JSON keys to PascalCase fields.
	var raw map[string]interface{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "os_detection", raw["stage"])
	assert.Equal(t, "syn", raw["scan_type"])
	assert.Equal(t, "22,80,443", raw["ports"])
	assert.Equal(t, "no OS information", raw["reason"])
	assert.NotContains(t, raw, "Stage", "response keys must be snake_case")
	assert.NotContains(t, raw, "ScanType", "response keys must be snake_case")
	assert.NotContains(t, raw, "OSDetection", "response keys must be snake_case")
}

func TestSmartScan_EvaluateHost_NotFound_Returns404(t *testing.T) {
	hostID := uuid.New()
	svc := &mockSmartScanServicer{
		evaluateHostByIDFn: func(_ context.Context, _ uuid.UUID) (*services.ScanStage, error) {
			return nil, apierrors.NewScanError(apierrors.CodeNotFound, "host not found")
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET",
		"/api/v1/smart-scan/hosts/"+hostID.String()+"/stage", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestSmartScan_EvaluateHost_InvalidID_Returns400(t *testing.T) {
	w := routeSmartScan(newSmartScanHandler(&mockSmartScanServicer{}),
		"GET", "/api/v1/smart-scan/hosts/not-a-uuid/stage", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── TriggerHost ───────────────────────────────────────────────────────────────

func TestSmartScan_TriggerHost_NoOS_Returns202WithScanID(t *testing.T) {
	hostID := uuid.New()
	scanID := uuid.New()
	svc := &mockSmartScanServicer{
		queueSmartScanFn: func(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
			assert.Equal(t, hostID, id)
			return scanID, nil // non-nil scan ID → queued
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST",
		"/api/v1/smart-scan/hosts/"+hostID.String()+"/trigger", nil)
	require.Equal(t, http.StatusAccepted, w.Code)

	var resp triggerHostResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.Queued)
	assert.Equal(t, scanID.String(), resp.ScanID)
}

func TestSmartScan_TriggerHost_SkipReason(t *testing.T) {
	hostID := uuid.New()
	svc := &mockSmartScanServicer{
		skipReason: "tried recently on 2026-12-10 12:00 UTC",
		queueSmartScanFn: func(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
			return uuid.Nil, nil // nil UUID → no scan needed
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST",
		"/api/v1/smart-scan/hosts/"+hostID.String()+"/trigger", nil)
	require.Equal(t, http.StatusOK, w.Code)

	var resp triggerHostResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.False(t, resp.Queued)
	assert.Equal(t, "tried recently on 2026-12-10 12:00 UTC", resp.Message)
	assert.Empty(t, resp.ScanID)
}

// ── RefreshIdentity ───────────────────────────────────────────────────────────

func TestSmartScan_RefreshIdentity_Returns202WithScanID(t *testing.T) {
	hostID := uuid.New()
	scanID := uuid.New()
	svc := &mockSmartScanServicer{
		queueIdentityEnrichmentFn: func(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
			assert.Equal(t, hostID, id)
			return scanID, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST",
		"/api/v1/smart-scan/hosts/"+hostID.String()+"/refresh-identity", nil)
	require.Equal(t, http.StatusAccepted, w.Code)

	var resp triggerHostResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.True(t, resp.Queued)
	assert.Equal(t, scanID.String(), resp.ScanID)
	assert.Equal(t, hostID.String(), resp.HostID)
}

func TestSmartScan_RefreshIdentity_BadUUID_Returns400(t *testing.T) {
	svc := &mockSmartScanServicer{}
	w := routeSmartScan(newSmartScanHandler(svc), "POST",
		"/api/v1/smart-scan/hosts/not-a-uuid/refresh-identity", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── TriggerBatch ──────────────────────────────────────────────────────────────

func TestSmartScan_TriggerBatch_QueuesUpToLimit(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			assert.Equal(t, 5, f.Limit)
			assert.True(t, f.ExcludeSlow)
			return &services.BatchResult{
				Queued:  5,
				Skipped: 2,
				Details: []services.BatchDetailEntry{},
			}, nil
		},
	}

	body, _ := json.Marshal(map[string]any{"limit": 5, "exclude_slow": true})
	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", body)
	require.Equal(t, http.StatusAccepted, w.Code)

	var result services.BatchResult
	require.NoError(t, json.NewDecoder(w.Body).Decode(&result))
	assert.Equal(t, 5, result.Queued)
	assert.LessOrEqual(t, result.Queued, 5)
}

// TestSmartScan_TriggerBatch_ReportsInFlightSkips checks the wire keys of a
// batch that skipped hosts whose stage was already pending or running.
func TestSmartScan_TriggerBatch_ReportsInFlightSkips(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, _ services.BatchFilter) (*services.BatchResult, error) {
			return &services.BatchResult{
				Skipped:  2,
				InFlight: 2,
				Details:  []services.BatchDetailEntry{},
			}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", nil)
	require.Equal(t, http.StatusAccepted, w.Code)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.InDelta(t, 0, raw["queued"], 0)
	assert.InDelta(t, 2, raw["skipped"], 0)
	assert.InDelta(t, 2, raw["in_flight"], 0)
	assert.Equal(t, []any{}, raw["details"])
}

// TestSmartScan_TriggerBatch_ReportsVacatedSkips checks the wire key of the
// hosts a batch skipped because another host holds their address.
func TestSmartScan_TriggerBatch_ReportsVacatedSkips(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, _ services.BatchFilter) (*services.BatchResult, error) {
			return &services.BatchResult{Skipped: 1, Vacated: 1, Details: []services.BatchDetailEntry{}}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", nil)
	require.Equal(t, http.StatusAccepted, w.Code)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.InDelta(t, 1, raw["skipped"], 0)
	assert.InDelta(t, 1, raw["vacated"], 0)
}

func TestSmartScan_TriggerBatch_InvalidHostID_Returns400(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"host_ids": []string{"not-a-uuid"}})
	w := routeSmartScan(newSmartScanHandler(&mockSmartScanServicer{}),
		"POST", "/api/v1/smart-scan/trigger-batch", body)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSmartScan_TriggerBatch_EmptyBody_UsesDefaults(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			assert.Equal(t, services.DefaultBatchLimit, f.Limit, "empty body should use the default limit")
			assert.Empty(t, f.Stage)
			return &services.BatchResult{Details: []services.BatchDetailEntry{}}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", nil)
	assert.Equal(t, http.StatusAccepted, w.Code)
}

// ── GetProfileRecommendations ─────────────────────────────────────────────────

func TestSmartScan_GetProfileRecommendations_ReturnsRecommendations(t *testing.T) {
	svc := &mockSmartScanServicer{
		getProfileRecommendationsFn: func(_ context.Context) ([]services.ProfileRecommendation, error) {
			return []services.ProfileRecommendation{
				{OSFamily: "Linux", HostCount: 5, ProfileID: "p1", ProfileName: "Linux Standard",
					Action: "port_expansion", HostIDs: []string{"00000000-0000-0000-0000-000000000001"}},
				{OSFamily: "Windows", HostCount: 3, ProfileID: "p2", ProfileName: "Windows Standard",
					Action: "port_expansion"},
			}, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET", "/api/v1/smart-scan/profile-recommendations", nil)
	require.Equal(t, http.StatusOK, w.Code)

	assert.Contains(t, w.Body.String(), `"host_ids":["00000000-0000-0000-0000-000000000001"]`)
	var body []services.ProfileRecommendation
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	require.Len(t, body, 2)
	assert.Equal(t, "Linux", body[0].OSFamily)
	assert.Equal(t, 5, body[0].HostCount)
	assert.Equal(t, "Linux Standard", body[0].ProfileName)
	assert.Equal(t, "Windows", body[1].OSFamily)
}

func TestSmartScan_GetProfileRecommendations_EmptyResult_ReturnsEmptyArray(t *testing.T) {
	svc := &mockSmartScanServicer{
		getProfileRecommendationsFn: func(_ context.Context) ([]services.ProfileRecommendation, error) {
			return nil, nil
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET", "/api/v1/smart-scan/profile-recommendations", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Pin the wire format: the handler must serialize nil service result as []
	// not null. bytes.Buffer.String() does not advance the read position, so
	// decoding from the same body afterwards still works.
	assert.Equal(t, "[]\n", w.Body.String(), "empty result must serialize as [] not null")
	var body []services.ProfileRecommendation
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.NotNil(t, body)
	assert.Empty(t, body)
}

func TestSmartScan_GetProfileRecommendations_ServiceError_Returns500(t *testing.T) {
	svc := &mockSmartScanServicer{
		getProfileRecommendationsFn: func(_ context.Context) ([]services.ProfileRecommendation, error) {
			return nil, fmt.Errorf("db unavailable")
		},
	}

	w := routeSmartScan(newSmartScanHandler(svc), "GET", "/api/v1/smart-scan/profile-recommendations", nil)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestSmartScan_TriggerBatch_OSFamily_PassedToFilter(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			assert.Equal(t, "linux", f.OSFamily)
			return &services.BatchResult{Queued: 3, Details: []services.BatchDetailEntry{}}, nil
		},
	}

	body, _ := json.Marshal(map[string]any{"os_family": "linux", "stage": "port_expansion"})
	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", body)
	require.Equal(t, http.StatusAccepted, w.Code)

	var result services.BatchResult
	require.NoError(t, json.NewDecoder(w.Body).Decode(&result))
	assert.Equal(t, 3, result.Queued)
}

// ── hosts that may not be scanned ─────────────────────────────────────────────

func TestSmartScan_UnscannableHost_Returns409WithReason(t *testing.T) {
	const reason = "host address is covered by a network exclusion"
	conflict := func(context.Context, uuid.UUID) (uuid.UUID, error) {
		return uuid.Nil, apierrors.NewScanError(apierrors.CodeConflict, reason)
	}
	svc := &mockSmartScanServicer{queueSmartScanFn: conflict, queueIdentityEnrichmentFn: conflict}
	hostID := uuid.New()

	for _, action := range []string{"trigger", "refresh-identity"} {
		t.Run(action, func(t *testing.T) {
			w := routeSmartScan(newSmartScanHandler(svc), "POST",
				"/api/v1/smart-scan/hosts/"+hostID.String()+"/"+action, nil)
			require.Equal(t, http.StatusConflict, w.Code)

			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Contains(t, resp["message"], reason)
		})
	}
}

func TestSmartScan_TriggerHost_ServiceError_Returns500(t *testing.T) {
	svc := &mockSmartScanServicer{
		queueSmartScanFn: func(context.Context, uuid.UUID) (uuid.UUID, error) {
			return uuid.Nil, fmt.Errorf("failed to load exclusions: connection reset")
		},
	}
	w := routeSmartScan(newSmartScanHandler(svc), "POST",
		"/api/v1/smart-scan/hosts/"+uuid.New().String()+"/trigger", nil)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestSmartScanIPv6Refusal(t *testing.T) {
	const reason = "IPv6 targets are not supported: \"2001:db8::1\""
	err := apierrors.NewScanError(apierrors.CodeValidation, reason)
	refuse := func(context.Context, uuid.UUID) (uuid.UUID, error) { return uuid.Nil, err }
	svc := &mockSmartScanServicer{
		queueSmartScanFn: refuse, queueIdentityEnrichmentFn: refuse,
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) { return nil, err },
	}
	host := "/hosts/" + uuid.NewString()
	for _, path := range []string{host + "/trigger", host + "/refresh-identity", "/trigger-batch"} {
		w := routeSmartScan(newSmartScanHandler(svc), http.MethodPost, "/api/v1/smart-scan"+path, nil)
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, reason, decodeErrorBody(t, w))
	}
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	w := triggerFiltered(h.WithSmartScanQueuer(svc), "", `{"host_ids":["`+uuid.NewString()+`"]}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, reason, decodeErrorBody(t, w))
}

func TestSmartScanIPv6NetworkFilter(t *testing.T) {
	const cidr = "2001:db8::/64"
	const reason = `IPv6 targets are not supported: "2001:db8::/64"`
	svc := &mockSmartScanServicer{}
	w := routeSmartScan(newSmartScanHandler(svc), http.MethodPost, "/api/v1/smart-scan/trigger-batch",
		[]byte(`{"network_cidr":"`+cidr+`"}`))
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, reason, decodeErrorBody(t, w))

	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	w = triggerFiltered(h.WithSmartScanQueuer(svc), "?network="+cidr, `{"all_matching":true}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, reason, decodeErrorBody(t, w))
}
