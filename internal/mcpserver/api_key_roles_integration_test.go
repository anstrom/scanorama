//go:build integration

package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

func TestMCPClientUsesAPIKeyRole(t *testing.T) {
	database, handler := liveAPI(t)
	key, err := auth.GenerateAPIKey("Example inventory MCP", auth.RoleReadonly)
	require.NoError(t, err)
	_, err = auth.NewAPIKeyRepository(database).CreateAPIKey(key)
	require.NoError(t, err)

	transport := scanTransport(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result(), nil
	})
	client, err := NewClient("https://scanorama.example.test", key.Key, "test", &http.Client{Transport: transport})
	require.NoError(t, err)

	var inventory map[string]any
	require.NoError(t, client.get(t.Context(), "/hosts", nil, &inventory))
	assert.NotEmpty(t, inventory)
	body := map[string]any{"tags": []string{"example"}}
	err = client.send(t.Context(), http.MethodPost, "/hosts/bulk/tags", body, nil)
	assert.True(t, isStatus(err, http.StatusForbidden), "%v", err)
}
