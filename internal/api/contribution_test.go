package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContributionRouteAuthentication(t *testing.T) {
	const path = "/api/v1/products/contributions/preview"
	cfg := createTestConfig()
	server, err := New(cfg, nil)
	require.NoError(t, err)
	headers := map[string]string{"Content-Type": "application/json"}
	require.Equal(t, http.StatusForbidden, serve(t, server, http.MethodPost, path, headers).Code)
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{"reader-key"}
	server, err = New(cfg, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, serve(t, server, http.MethodPost, path, headers).Code)
	headers["X-API-Key"] = "reader-key"
	require.Equal(t, http.StatusBadRequest, serve(t, server, http.MethodPost, path, headers).Code)
	require.Equal(t, http.StatusMethodNotAllowed, serve(t, server, http.MethodGet, path, headers).Code)
}
