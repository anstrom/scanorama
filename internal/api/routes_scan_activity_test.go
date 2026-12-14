package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
)

// TestScanRoutes_ActivityNotShadowedByID checks that /scans/activity is
// registered and matched before the /scans/{id} route.
func TestScanRoutes_ActivityNotShadowedByID(t *testing.T) {
	router := mux.NewRouter()
	(&Server{}).setupScanRoutes(router, &apihandlers.ScanHandler{})

	var match mux.RouteMatch
	req := httptest.NewRequest(http.MethodGet, "/scans/activity", http.NoBody)
	require.True(t, router.Match(req, &match), "GET /scans/activity must be routed")

	tmpl, err := match.Route.GetPathTemplate()
	require.NoError(t, err)
	assert.Equal(t, "/scans/activity", tmpl)
}
