package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
)

func TestDeviceDecisionRoute(t *testing.T) {
	router := mux.NewRouter()
	(&Server{}).setupDeviceRoutes(router, &apihandlers.DeviceHandler{})

	id := uuid.NewString()
	req := httptest.NewRequest(http.MethodGet, "/hosts/"+id+"/device-decisions", http.NoBody)
	var match mux.RouteMatch
	require.True(t, router.Match(req, &match))
	assert.Equal(t, id, match.Vars["id"])

	// The host UUID constraint rejects malformed paths before handler validation.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/invalid/device-decisions", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
