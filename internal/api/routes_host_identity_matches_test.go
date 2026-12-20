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

func TestHostIdentityMatchesRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	id := uuid.New()
	path := "/hosts/" + id.String() + "/identity-matches"
	svc.EXPECT().GetHostIdentityMatches(gomock.Any(), id, 100, 100).Return([]db.HostIdentityMatch{}, 52, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?page=2&page_size=150", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, []any{}, raw["data"])
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 100.0, "total_items": 52.0, "total_pages": 1.0,
	}, raw["pagination"])

	// The host UUID constraint rejects malformed paths before handler validation.
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/invalid/identity-matches", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestHostIdentityDecisionsRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	id := uuid.New()
	path := "/hosts/" + id.String() + "/identity-decisions"
	svc.EXPECT().GetHostIdentityDecisions(gomock.Any(), id, 100, 100).
		Return([]db.HostIdentityDecisionRecord{}, 52, nil)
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
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/invalid/identity-decisions", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestHostIdentityDecisionRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockHostServicer(gomock.NewController(t))
	(&Server{}).setupHostRoutes(router, apihandlers.NewHostHandler(svc, slog.Default(), nil))
	hostID, otherID := uuid.New(), uuid.New()
	version := strings.Repeat("ab", 32)
	path := "/hosts/" + hostID.String() + "/identity-matches/" + otherID.String() + "/decision"
	svc.EXPECT().DecideHostIdentity(gomock.Any(), hostID, otherID, db.HostIdentityDecision{
		Action: "keep_separate", EvidenceVersion: version,
	}, db.DecisionActor{Kind: "unauthenticated"}).Return(nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path,
		strings.NewReader(`{"action":"keep_separate","evidence_version":"`+version+`"}`)))
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// Both UUID constraints reject malformed paths before handler validation.
	for _, bad := range []string{
		"/hosts/invalid/identity-matches/" + otherID.String() + "/decision",
		"/hosts/" + hostID.String() + "/identity-matches/invalid/decision",
	} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, bad, http.NoBody))
		assert.Equal(t, http.StatusNotFound, w.Code, bad)
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
