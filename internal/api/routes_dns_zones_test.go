package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// New registers every DNS zone endpoint and the service its maintenance loop
// syncs through.
func TestNew_RegistersDNSZoneRoutes(t *testing.T) {
	srv, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	require.NotNil(t, srv.dnsZones)

	id := uuid.NewString()
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/dns-zones"},
		{http.MethodPost, "/api/v1/dns-zones"},
		{http.MethodGet, "/api/v1/dns-zones/" + id},
		{http.MethodPut, "/api/v1/dns-zones/" + id},
		{http.MethodDelete, "/api/v1/dns-zones/" + id},
		{http.MethodPost, "/api/v1/dns-zones/" + id + "/sync"},
		{http.MethodGet, "/api/v1/dns-zones/" + id + "/records"},
	}
	for _, rt := range routes {
		var match mux.RouteMatch
		req := httptest.NewRequest(rt.method, rt.path, http.NoBody)
		assert.True(t, srv.GetRouter().Match(req, &match), "%s %s", rt.method, rt.path)
		assert.NoError(t, match.MatchErr, "%s %s", rt.method, rt.path)
	}

	// A malformed ID does not reach the handlers.
	var match mux.RouteMatch
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dns-zones/not-a-uuid/sync", http.NoBody)
	srv.GetRouter().Match(req, &match)
	assert.Error(t, match.MatchErr)
}
