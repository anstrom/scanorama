package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
)

func TestScanActivityRouteReturnsNotFound(t *testing.T) {
	router := mux.NewRouter()
	(&Server{}).setupScanRoutes(router, &apihandlers.ScanHandler{})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/scans/activity", http.NoBody))
	require.Equal(t, http.StatusNotFound, w.Code)
}
