package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/config"
)

func TestServer_AppliesMaxRequestSize(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.MaxRequestSize = 100
	server, err := New(cfg, nil)
	require.NoError(t, err)

	body := `{"name":"` + strings.Repeat("a", 100) + `"}`
	for _, path := range []string{"/api/v1/groups", "/api/v1/smart-scan/trigger-batch"} {
		for name, reader := range map[string]io.Reader{
			"known length": strings.NewReader(body),
			"chunked":      io.NopCloser(strings.NewReader(body)),
		} {
			t.Run(path+" "+name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, path, reader)
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				server.router.ServeHTTP(w, req)

				assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
				var raw map[string]any
				require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
				assert.Contains(t, raw["message"], "request body too large (max 100 bytes)")
			})
		}
	}
}

// The default setting must match the limit handlers use without one, so that
// an install that does not set it keeps its limit.
func TestDefaultMaxRequestSizeMatchesHandlers(t *testing.T) {
	assert.Equal(t, apihandlers.DefaultMaxRequestBodySize, config.Default().API.MaxRequestSize)
}
