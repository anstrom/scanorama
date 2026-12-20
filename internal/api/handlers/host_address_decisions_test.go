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

const testCandidateMAC = "02:00:00:00:00:0a"

func replaceBody(mac, version string) string {
	return `{"action":"replace","confirmed_mac":"` + mac + `","evidence_version":"` + version + `"}`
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

func TestHostHandler_DecideHostAddressCandidate_Replace(t *testing.T) {
	hostID, candidateID := uuid.New(), uuid.New()
	key := &auth.APIKeyInfo{ID: uuid.NewString(), Name: "Operations"}
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, db.HostAddressDecision{
		Action: "replace", ConfirmedMAC: testCandidateMAC, EvidenceVersion: testEvidenceVersion,
	}, db.DecisionActor{Kind: auth.SessionMethodAPIKey, APIKeyID: key.ID, Name: key.Name}).Return(nil)

	ctx := context.WithValue(t.Context(), middleware.APIKeyInfoKey, key)
	w := postAddressDecision(ctx, t, svc, addressDecisionPath(hostID.String(), candidateID.String()),
		replaceBody(testCandidateMAC, testEvidenceVersion))
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Empty(t, w.Body.String())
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
		{"unknown action", path, addressDecisionBody("reassign", testEvidenceVersion), "action must be"},
		{"uppercase action", path, addressDecisionBody("MERGE", testEvidenceVersion), "action must be"},
		{"uppercase replace action", path,
			`{"action":"REPLACE","confirmed_mac":"` + testCandidateMAC + `","evidence_version":"` +
				testEvidenceVersion + `"}`, "action must be"},
		{"replace without confirmed_mac", path, addressDecisionBody("replace", testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace with uppercase MAC", path, replaceBody(strings.ToUpper(testCandidateMAC), testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace with dashed MAC", path, replaceBody("02-00-00-00-00-0a", testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace with bare MAC", path, replaceBody("02000000000a", testEvidenceVersion), "confirmed_mac must be"},
		{"replace with short MAC", path, replaceBody(testCandidateMAC[3:], testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace with padded MAC", path, replaceBody(" "+testCandidateMAC, testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace with trailing newline", path, replaceBody(testCandidateMAC+`\n`, testEvidenceVersion),
			"confirmed_mac must be"},
		{"replace without version", path, `{"action":"replace","confirmed_mac":"` + testCandidateMAC + `"}`,
			"evidence_version"},
		{"replace with short version", path, replaceBody(testCandidateMAC, testEvidenceVersion[1:]),
			"evidence_version"},
		{"merge with empty confirmation", path,
			`{"action":"merge","confirmed_mac":"","evidence_version":"` + testEvidenceVersion + `"}`,
			"confirmed_mac is only accepted"},
		{"merge with null confirmation", path,
			`{"action":"merge","confirmed_mac":null,"evidence_version":"` + testEvidenceVersion + `"}`,
			"confirmed_mac is only accepted"},
		{"keep separate with null confirmation", path,
			`{"action":"keep_separate","confirmed_mac":null,"evidence_version":"` + testEvidenceVersion + `"}`,
			"confirmed_mac is only accepted"},
		{"keep separate with empty confirmation", path,
			`{"action":"keep_separate","CONFIRMED_MAC":"","evidence_version":"` + testEvidenceVersion + `"}`,
			"confirmed_mac is only accepted"},
		{"merge with confirmed_mac", path,
			`{"action":"merge","confirmed_mac":"` + testCandidateMAC + `","evidence_version":"` +
				testEvidenceVersion + `"}`, "confirmed_mac is only accepted"},
		{"keep_separate with confirmed_mac", path,
			`{"action":"keep_separate","confirmed_mac":"` + testCandidateMAC + `","evidence_version":"` +
				testEvidenceVersion + `"}`, "confirmed_mac is only accepted"},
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
		{"stale replace evidence", "replace", conflict("comparison changed, review again"), http.StatusConflict},
		{"replace unavailable", "replace", conflict("replace unavailable"), http.StatusConflict},
		{"reviewed MAC differs", "replace", conflict("confirmed MAC does not match candidate"),
			http.StatusConflict},
		{"unknown replace host", "replace",
			apierrors.NewScanError(apierrors.CodeNotFound, "host not found"), http.StatusNotFound},
		{"replace database", "replace", assert.AnError, http.StatusInternalServerError},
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
			decision := db.HostAddressDecision{Action: tc.action, EvidenceVersion: testEvidenceVersion}
			body := addressDecisionBody(tc.action, testEvidenceVersion)
			if tc.action == "replace" {
				decision.ConfirmedMAC = testCandidateMAC
				body = replaceBody(testCandidateMAC, testEvidenceVersion)
			}
			svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, decision, gomock.Any()).
				Return(tc.err)
			w := postAddressDecision(t.Context(), t, svc, addressDecisionPath(hostID.String(), candidateID.String()),
				body)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.NotEmpty(t, raw["message"])
		})
	}
}
