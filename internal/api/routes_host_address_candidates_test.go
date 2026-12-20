package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
