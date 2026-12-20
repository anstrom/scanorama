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

var testEvidenceVersion = strings.Repeat("0123456789abcdef", 4)

func decisionPath(hostID, otherID string) string {
	return "/hosts/" + hostID + "/identity-matches/" + otherID + "/decision"
}

// postIdentityDecision sends body to the decision handler and returns the response.
func postIdentityDecision(
	ctx context.Context, t *testing.T, svc HostServicer, path, body string,
) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry())
	router := mux.NewRouter()
	router.HandleFunc("/hosts/{id}/identity-matches/{otherId}/decision", h.DecideHostIdentity).Methods(http.MethodPost)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestHostHandler_DecideHostIdentity_Success(t *testing.T) {
	hostID, otherID := uuid.New(), uuid.New()
	key := &auth.APIKeyInfo{ID: uuid.NewString(), Name: "Operations"}
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	svc.EXPECT().DecideHostIdentity(gomock.Any(), hostID, otherID, db.HostIdentityDecision{
		Action: "merge", EvidenceVersion: testEvidenceVersion, DeviceName: "Desk ✓",
	}, db.DecisionActor{Kind: auth.SessionMethodAPIKey, APIKeyID: key.ID, Name: key.Name}).Return(nil)

	ctx := context.WithValue(t.Context(), middleware.APIKeyInfoKey, key)
	body := `{"action":"merge","evidence_version":"` + testEvidenceVersion + `","device_name":"  Desk ✓ "}`
	w := postIdentityDecision(ctx, t, svc, decisionPath(hostID.String(), otherID.String()), body)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Empty(t, w.Body.String())
}

func TestHostHandler_DecideHostIdentity_KeepSeparateUnauthenticated(t *testing.T) {
	hostID, otherID := uuid.New(), uuid.New()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	svc.EXPECT().DecideHostIdentity(gomock.Any(), hostID, otherID, db.HostIdentityDecision{
		Action: "keep_separate", EvidenceVersion: testEvidenceVersion,
	}, db.DecisionActor{Kind: "unauthenticated"}).Return(nil)

	body := `{"action":"keep_separate","evidence_version":"` + testEvidenceVersion + `"}`
	w := postIdentityDecision(t.Context(), t, svc, decisionPath(hostID.String(), otherID.String()), body)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestHostHandler_DecideHostIdentity_BadRequest(t *testing.T) {
	hostID, otherID := uuid.New().String(), uuid.New().String()
	valid := func(extra string) string {
		return `{"action":"merge","evidence_version":"` + testEvidenceVersion + `"` + extra + `}`
	}
	tests := []struct {
		name, path, body, message string
	}{
		{"invalid host id", decisionPath("bad", otherID), valid(""), "invalid id"},
		{"invalid other id", decisionPath(hostID, "bad"), valid(""), "invalid otherId"},
		{"same host", decisionPath(hostID, hostID), valid(""), "compared with itself"},
		{"malformed json", decisionPath(hostID, otherID), `{"action":`, "invalid JSON"},
		{"unknown field", decisionPath(hostID, otherID), valid(`,"actor_kind":"oidc"`), "invalid JSON"},
		{"missing action", decisionPath(hostID, otherID),
			`{"evidence_version":"` + testEvidenceVersion + `"}`, "action must be"},
		{"unknown action", decisionPath(hostID, otherID),
			`{"action":"split","evidence_version":"` + testEvidenceVersion + `"}`, "action must be"},
		{"missing version", decisionPath(hostID, otherID), `{"action":"merge"}`, "evidence_version"},
		{"uppercase version", decisionPath(hostID, otherID),
			`{"action":"merge","evidence_version":"` + strings.ToUpper(testEvidenceVersion) + `"}`,
			"evidence_version"},
		{"short version", decisionPath(hostID, otherID),
			`{"action":"merge","evidence_version":"` + testEvidenceVersion[1:] + `"}`, "evidence_version"},
		{"blank name", decisionPath(hostID, otherID), valid(`,"device_name":"   "`), "must not be blank"},
		{"long name", decisionPath(hostID, otherID),
			valid(`,"device_name":"` + strings.Repeat("é", maxIdentityDeviceNameLength+1) + `"`), "too long"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// nilHostServicer panics if validation lets the request through.
			w := postIdentityDecision(t.Context(), t, nilHostServicer{}, tc.path, tc.body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.Contains(t, raw["message"], tc.message)
		})
	}
}

func TestHostHandler_DecideHostIdentity_MaxLengthName(t *testing.T) {
	hostID, otherID := uuid.New(), uuid.New()
	name := strings.Repeat("é", maxIdentityDeviceNameLength)
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	svc.EXPECT().DecideHostIdentity(gomock.Any(), hostID, otherID, db.HostIdentityDecision{
		Action: "merge", EvidenceVersion: testEvidenceVersion, DeviceName: name,
	}, gomock.Any()).Return(nil)
	body := `{"action":"merge","evidence_version":"` + testEvidenceVersion + `","device_name":"` + name + `"}`
	w := postIdentityDecision(t.Context(), t, svc, decisionPath(hostID.String(), otherID.String()), body)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestHostHandler_DecideHostIdentity_ServiceErrors(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{"not found", apierrors.NewScanError(apierrors.CodeNotFound, "host not found"), http.StatusNotFound},
		{"conflict", apierrors.NewScanError(apierrors.CodeConflict, "evidence changed"), http.StatusConflict},
		{"name required", apierrors.NewScanError(apierrors.CodeValidation, "device_name is required"),
			http.StatusBadRequest},
		{"database", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hostID, otherID := uuid.New(), uuid.New()
			svc := mocks.NewMockHostServicer(gomock.NewController(t))
			svc.EXPECT().DecideHostIdentity(gomock.Any(), hostID, otherID, gomock.Any(), gomock.Any()).Return(tc.err)
			body := `{"action":"keep_separate","evidence_version":"` + testEvidenceVersion + `"}`
			w := postIdentityDecision(t.Context(), t, svc, decisionPath(hostID.String(), otherID.String()), body)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.NotEmpty(t, raw["message"])
		})
	}
}
