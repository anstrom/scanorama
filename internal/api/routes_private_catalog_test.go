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
	privateCatalogPath = "/api/v1/private-catalog"
	configCatalogKey   = "config-catalog-test-key"
	secondCatalogKey   = "another-config-catalog-test-key"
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

func privateCatalogRouteServer(t *testing.T, authEnabled, allowWrites bool) (*Server, string, sqlmock.Sqlmock) {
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

func TestPrivateCatalogRoutesRequireAuthenticationBeforeInitialization(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		key     string
		status  int
	}{
		{"disabled", false, configCatalogKey, http.StatusForbidden},
		{"missing", true, "", http.StatusUnauthorized},
		{"invalid", true, "invalid-catalog-key", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, dir, _ := privateCatalogRouteServer(t, tc.enabled, true)
			assert.NoDirExists(t, dir)
			for _, route := range []struct{ method, path string }{
				{http.MethodGet, privateCatalogPath},
				{http.MethodGet, privateCatalogPath + "/hosts/" + uuid.NewString()},
				{http.MethodPost, privateCatalogPath + "/preview"},
				{http.MethodPost, privateCatalogPath + "/confirm"},
			} {
				rec := catalogRouteRequest(t, srv, route.method, route.path, tc.key, nil)
				assert.Equal(t, tc.status, rec.Code, route.path)
			}
			assert.NoDirExists(t, dir)
		})
	}
}

func TestPrivateCatalogRoutesDefaultWritePolicy(t *testing.T) {
	srv, dir, mock := privateCatalogRouteServer(t, true, false)
	confirm := catalogRouteRequest(t, srv, http.MethodPost, privateCatalogPath+"/confirm",
		configCatalogKey, map[string]any{"handle": "unused"})
	assert.Equal(t, http.StatusForbidden, confirm.Code)
	assert.NoDirExists(t, dir)
	mock.ExpectQuery(`GROUP BY h.id, h.last_seen`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	proposal := previewCatalogRoute(t, srv)
	assert.NotEmpty(t, proposal["handle"])
	assert.DirExists(t, dir)
	assert.NoFileExists(t, filepath.Join(dir, "catalog.json"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func previewCatalogRoute(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	list := catalogRouteRequest(t, srv, http.MethodGet, privateCatalogPath, configCatalogKey, nil)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	assert.Equal(t, "no-store", list.Header().Get("Cache-Control"))
	var snapshot map[string]any
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &snapshot))
	assert.Equal(t, []any{}, snapshot["rules"])
	assert.Equal(t, []any{}, snapshot["diagnostics"])
	assert.Equal(t, false, snapshot["can_rollback"])
	require.NotEmpty(t, snapshot["entries"])
	body := map[string]any{
		"revision": snapshot["revision"], "action": "upsert",
		"rule": map[string]any{"id": "local-example", "yaml": `schema_version: 1
kind: product
id: local-example
name: Example
manufacturer: Example
provenance: Synthetic
rules:
  - {signal: hostname, operator: exact, pattern: home-heater, strength: strong}
`},
	}
	preview := catalogRouteRequest(t, srv, http.MethodPost, privateCatalogPath+"/preview", configCatalogKey, body)
	require.Equal(t, http.StatusOK, preview.Code, preview.Body.String())
	var response map[string]any
	require.NoError(t, json.Unmarshal(preview.Body.Bytes(), &response))
	assert.Equal(t, snapshot["revision"], response["revision"])
	assert.NotEmpty(t, response["expires_at"])
	assert.Equal(t, float64(0), response["impact"].(map[string]any)["unrelated_affected"])
	rule := response["changes"].([]any)[0].(map[string]any)["after"].(map[string]any)
	assert.Equal(t, false, rule["disabled"])
	return response
}

func TestPrivateCatalogRoutesConfirmBindsConfigKey(t *testing.T) {
	srv, dir, mock := privateCatalogRouteServer(t, true, true)
	assert.NoDirExists(t, dir)
	mock.ExpectQuery(`GROUP BY h.id, h.last_seen`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	preview := previewCatalogRoute(t, srv)
	body := map[string]any{"handle": preview["handle"]}
	confirm := func(key string) *httptest.ResponseRecorder {
		return catalogRouteRequest(t, srv, http.MethodPost, privateCatalogPath+"/confirm", key, body)
	}
	assert.Equal(t, http.StatusConflict, confirm(secondCatalogKey).Code)
	assert.NoFileExists(t, filepath.Join(dir, "catalog.json"))
	saved := confirm(configCatalogKey)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	var response map[string]any
	require.NoError(t, json.Unmarshal(saved.Body.Bytes(), &response))
	assert.NotEqual(t, preview["revision"], response["revision"])
	assert.FileExists(t, filepath.Join(dir, "catalog.json"))
	assert.Equal(t, http.StatusConflict, confirm(configCatalogKey).Code)
	badHost := catalogRouteRequest(t, srv, http.MethodGet,
		privateCatalogPath+"/hosts/not-a-uuid", configCatalogKey, nil)
	assert.Equal(t, http.StatusNotFound, badHost.Code)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrivateCatalogRoutesStoreFailureDoesNotAffectServer(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{configCatalogKey}
	srv, err := New(cfg, nil)
	require.NoError(t, err)
	rec := catalogRouteRequest(t, srv, http.MethodGet, privateCatalogPath, configCatalogKey, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), "host repository")
	assert.Equal(t, http.StatusOK,
		catalogRouteRequest(t, srv, http.MethodGet, "/api/v1/version", "", nil).Code)
}
