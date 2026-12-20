package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
)

func TestHostAddressCandidatesRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	id := uuid.New()
	path := "/hosts/" + id.String() + "/address-candidates"
	svc.EXPECT().GetHostAddressCandidates(gomock.Any(), id, 100, 100).
		Return([]db.HostAddressCandidate{}, 52, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?page=2&page_size=150", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, []any{}, raw["data"])
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 100.0, "total_items": 52.0, "total_pages": 1.0,
	}, raw["pagination"])

	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/invalid/address-candidates", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
	// Read-only: no write method is routed.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, http.NoBody))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, method)
	}
}

func TestHostAddressCandidateDecisionRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	hostID, candidateID := uuid.New(), uuid.New()
	version := strings.Repeat("ab", 32)
	path := "/hosts/" + hostID.String() + "/address-candidates/" + candidateID.String() + "/decision"
	for _, action := range []string{"merge", "keep_separate"} {
		svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, db.HostAddressDecision{
			Action: action, EvidenceVersion: version,
		}, db.DecisionActor{Kind: "unauthenticated"}).Return(nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path,
			strings.NewReader(`{"action":"`+action+`","evidence_version":"`+version+`"}`)))
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	}
	mac := "02:00:00:00:00:0a"
	svc.EXPECT().DecideHostAddressCandidate(gomock.Any(), hostID, candidateID, db.HostAddressDecision{
		Action: "replace", ConfirmedMAC: mac, EvidenceVersion: version,
	}, db.DecisionActor{Kind: "unauthenticated"}).Return(nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(
		`{"action":"replace","confirmed_mac":"`+mac+`","evidence_version":"`+version+`"}`)))
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// Both UUID constraints reject malformed paths before handler validation.
	for _, bad := range []string{
		"/hosts/invalid/address-candidates/" + candidateID.String() + "/decision",
		"/hosts/" + hostID.String() + "/address-candidates/invalid/decision",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, bad, http.NoBody))
		assert.Equal(t, http.StatusNotFound, w.Code, bad)
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestHostAddressDecisionsRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	id := uuid.New()
	path := "/hosts/" + id.String() + "/address-decisions"
	svc.EXPECT().GetHostAddressDecisions(gomock.Any(), id, 100, 100).
		Return([]db.HostAddressDecisionRecord{}, 52, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?page=2&page_size=150", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, []any{}, raw["data"])
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 100.0, "total_items": 52.0, "total_pages": 1.0,
	}, raw["pagination"])

	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/invalid/address-decisions", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
	// Read-only: decisions are recorded on the candidate, never through this path.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, http.NoBody))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, method)
	}
}
