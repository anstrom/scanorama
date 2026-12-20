package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

func addressDecisionPath(hostID, candidateID string) string {
	return "/hosts/" + hostID + "/address-candidates/" + candidateID + "/decision"
}

func addressDecisionBody(action, version string) string {
	return `{"action":"` + action + `","evidence_version":"` + version + `"}`
}

func keepSeparateBody(version string) string {
	return addressDecisionBody("keep_separate", version)
}

// postAddressDecision sends body to the address decision handler and returns the response.
func postAddressDecision(
	ctx context.Context, t *testing.T, svc HostServicer, path, body string,
) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router := mux.NewRouter()
	router.HandleFunc("/hosts/{id}/address-candidates/{candidateId}/decision", h.DecideHostAddressCandidate).
		Methods(http.MethodPost)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestHostHandler_DecideHostAddressCandidate_Success(t *testing.T) {
	for _, action := range []string{"merge", "keep_separate"} {
		t.Run(action, func(t *testing.T) {
			hostID, candidateID := uuid.New(), uuid.New()
			key := &auth.APIKeyInfo{ID: uuid.NewString(), Name: "Operations"}
			svc := mocks.NewMockHostServicer(gomock.NewController(t))
			svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, db.HostAddressDecision{
				Action: action, EvidenceVersion: testEvidenceVersion,
			}, db.DecisionActor{Kind: auth.SessionMethodAPIKey, APIKeyID: key.ID, Name: key.Name}).Return(nil)

			ctx := context.WithValue(t.Context(), middleware.APIKeyInfoKey, key)
			w := postAddressDecision(ctx, t, svc, addressDecisionPath(hostID.String(), candidateID.String()),
				addressDecisionBody(action, testEvidenceVersion))
			assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestHostHandler_DecideHostAddressCandidate_Unauthenticated(t *testing.T) {
	hostID, candidateID := uuid.New(), uuid.New()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, gomock.Any(),
		db.DecisionActor{Kind: "unauthenticated"}).Return(nil)
	w := postAddressDecision(t.Context(), t, svc, addressDecisionPath(hostID.String(), candidateID.String()),
		keepSeparateBody(testEvidenceVersion))
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestHostHandler_DecideHostAddressCandidate_BadRequest(t *testing.T) {
	hostID, candidateID := uuid.NewString(), uuid.NewString()
	path := addressDecisionPath(hostID, candidateID)
	valid := keepSeparateBody(testEvidenceVersion)
	tests := []struct {
		name, path, body, message string
	}{
		{"invalid host id", addressDecisionPath("bad", candidateID), valid, "invalid id"},
		{"invalid candidate id", addressDecisionPath(hostID, "bad"), valid, "invalid candidateId"},
		{"malformed json", path, `{"action":`, "invalid JSON"},
		{"unknown field", path,
			`{"action":"keep_separate","evidence_version":"` + testEvidenceVersion + `","device_name":"x"}`,
			"invalid JSON"},
		{"missing action", path, `{"evidence_version":"` + testEvidenceVersion + `"}`, "action must be"},
		// Replacing the host with the candidate is not supported.
		{"replace action", path, addressDecisionBody("replace", testEvidenceVersion), "action must be"},
		{"uppercase action", path, addressDecisionBody("MERGE", testEvidenceVersion), "action must be"},
		{"missing merge version", path, `{"action":"merge"}`, "evidence_version"},
		{"missing version", path, `{"action":"keep_separate"}`, "evidence_version"},
		{"uppercase version", path, keepSeparateBody(strings.ToUpper(testEvidenceVersion)), "evidence_version"},
		{"short version", path, keepSeparateBody(testEvidenceVersion[1:]), "evidence_version"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// nilHostServicer panics if validation lets the request through.
			w := postAddressDecision(t.Context(), t, nilHostServicer{}, tc.path, tc.body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.Contains(t, raw["message"], tc.message)
		})
	}
}

func TestHostHandler_DecideHostAddressCandidate_ServiceErrors(t *testing.T) {
	conflict := func(reason string) error { return apierrors.ErrConflictWithReason("address candidate", reason) }
	tests := []struct {
		name, action string
		err          error
		status       int
	}{
		{"unknown host", "keep_separate",
			apierrors.NewScanError(apierrors.CodeNotFound, "host not found"), http.StatusNotFound},
		{"stale evidence", "keep_separate", conflict("comparison changed, review again"), http.StatusConflict},
		{"stale merge evidence", "merge", conflict("comparison changed, review again"), http.StatusConflict},
		{"merge unavailable", "merge", conflict("merge unavailable"), http.StatusConflict},
		{"MAC known for another device", "merge", conflict("MAC belongs to another device"), http.StatusConflict},
		{"decided differently", "merge", conflict("candidate already kept separate"), http.StatusConflict},
		{"database", "merge", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hostID, candidateID := uuid.New(), uuid.New()
			svc := mocks.NewMockHostServicer(gomock.NewController(t))
			svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, db.HostAddressDecision{
				Action: tc.action, EvidenceVersion: testEvidenceVersion,
			}, gomock.Any()).Return(tc.err)
			w := postAddressDecision(t.Context(), t, svc, addressDecisionPath(hostID.String(), candidateID.String()),
				addressDecisionBody(tc.action, testEvidenceVersion))
			require.Equal(t, tc.status, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.NotEmpty(t, raw["message"])
		})
	}
}
