package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	configCatalogKey = "config-catalog-test-key"
	secondCatalogKey = "another-config-catalog-test-key"
)

func catalogRouteRequest(
	t *testing.T, srv *Server, method, path, key string, body map[string]any,
) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	out := httptest.NewRecorder()
	srv.GetRouter().ServeHTTP(out, req)
	return out
}

func catalogRouteServer(t *testing.T, authEnabled, allowWrites bool) (*Server, string, sqlmock.Sqlmock) {
	t.Helper()
	cfg := createTestConfig()
	cfg.Daemon.WorkDir = t.TempDir()
	cfg.API.AuthEnabled = authEnabled
	cfg.API.AllowCatalogWrites = allowWrites
	cfg.API.APIKeys = []string{configCatalogKey, secondCatalogKey}
	database, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	srv, err := New(cfg, &db.DB{DB: sqlx.NewDb(database, "sqlmock")})
	require.NoError(t, err)
	return srv, filepath.Join(cfg.Daemon.WorkDir, "products.d"), mock
}

func TestRetiredProductRoutes(t *testing.T) {
	const root = "/api/v1"
	host := "/hosts/" + uuid.NewString()
	for _, enabled := range []bool{true, false} {
		srv, _, _ := catalogRouteServer(t, enabled, true)
		for _, path := range []string{
			"/identity/catalog", host + "/identities/manual", host + "/identities/decisions",
			"/products", host + "/products", host + "/product", "/products/contributions/preview",
			"/private-catalog", "/private-catalog" + host, "/private-catalog/preview", "/private-catalog/confirm",
		} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
				rec := catalogRouteRequest(t, srv, method, root+path, configCatalogKey, nil)
				require.Equal(t, http.StatusNotFound, rec.Code, "%s %s", method, path)
				assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
				var body map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, "Not Found", body["error"])
			}
		}
		assert.Equal(t, http.StatusOK, catalogRouteRequest(t, srv, http.MethodGet, root+"/version", "", nil).Code)
	}
}
