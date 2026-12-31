package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/evidencerules"
)

const (
	productPath      = "/api/v1/catalog/products"
	localPath        = "/api/v1/local-rules"
	contributionPath = "/api/v1/catalog/contributions/preview"
)

func routeObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	return result
}

func TestCatalogRoutesAuthentication(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		srv, dir, mock := catalogRouteServer(t, enabled, true)
		require.NoError(t, os.Mkdir(dir, 0o700))
		data, err := os.ReadFile("../../test/fixtures/localrules/private-rules.json")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), data, 0o600))
		for _, tc := range []struct {
			method, path string
			disabled     int
		}{
			{http.MethodGet, productPath, 200}, {http.MethodGet, productPath + "/wiim-pro", 200},
			{http.MethodGet, productPath + "/local-hifi", 404}, {http.MethodGet, localPath, 403},
			{http.MethodGet, localPath + "/hosts/" + uuid.NewString(), 403},
			{http.MethodPost, localPath + "/preview", 403}, {http.MethodPost, localPath + "/confirm", 403},
			{http.MethodPost, contributionPath, 403},
		} {
			key, want := configCatalogKey, tc.disabled
			if enabled {
				key, want = "", http.StatusUnauthorized
			}
			rec := catalogRouteRequest(t, srv, tc.method, tc.path, key, nil)
			assert.Equal(t, want, rec.Code, tc.path)
			for _, hidden := range []string{"local-hifi", "Sample Hi-Fi", "sample-phone", "diagnostics", "rule_id"} {
				assert.NotContains(t, rec.Body.String(), hidden, tc.path)
			}
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestCatalogRoutePermissions(t *testing.T) {
	for _, role := range []string{auth.RoleReadonly, auth.RoleOperator, auth.RoleAdmin} {
		for name, allow := range map[string]bool{"enabled": true, "disabled": false} {
			t.Run(role+"/"+name, func(t *testing.T) {
				testCatalogSession(t, role, allow)
			})
		}
	}
}

func testCatalogSession(t *testing.T, role string, allow bool) {
	srv, dir, mock := catalogRouteServer(t, true, allow)
	canSave := allow && role == auth.RoleAdmin
	const issuer = "https://idp.example/tenant"
	const token = "catalog-session"
	srv.authenticator.WithOIDCIssuer(issuer)
	sessionID := uuid.NewString()
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, productPath, 200}, {http.MethodGet, productPath + "/wiim-pro", 200},
		{http.MethodGet, localPath, 200}, {http.MethodGet, localPath + "/hosts/bad", 400},
		{http.MethodPost, localPath + "/preview", 400}, {http.MethodPost, contributionPath, 400},
		{http.MethodPost, localPath + "/confirm", 409},
	} {
		now := time.Now()
		mock.ExpectQuery("FROM ui_sessions").WithArgs(sqlmock.AnyArg(), auth.HashToken(token)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "api_key_id", "name", "config_key_hash",
				"oidc_issuer",
				"oidc_subject", "display_name", "preferred_username", "role", "created_at", "expires_at"}).
				AddRow(sessionID, nil, nil, nil, issuer, "example", "Example", nil,
					role, now, now.Add(time.Hour)))
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{"handle":"absent"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		rec := httptest.NewRecorder()
		srv.GetRouter().ServeHTTP(rec, req)
		if tc.path == localPath {
			assert.Equal(t, canSave, routeObject(t, rec)["can_save"])
		}
		if tc.path == localPath+"/confirm" && !canSave {
			tc.want = http.StatusForbidden
		}
		assert.Equal(t, tc.want, rec.Code, tc.path)
	}
	assert.NoDirExists(t, dir)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCatalogRouteConfirmation(t *testing.T) {
	for _, allow := range []bool{false, true} {
		srv, dir, mock := catalogRouteServer(t, true, allow)
		get := func(path string) *httptest.ResponseRecorder {
			return catalogRouteRequest(t, srv, http.MethodGet, path, configCatalogKey, nil)
		}
		before := get(productPath)
		list := routeObject(t, get(localPath))
		assert.Equal(t, allow, list["can_save"])
		assert.Equal(t, routeObject(t, before)["revision"], list["revision"])
		assert.Equal(t, []any{}, list["rules"])
		assert.Equal(t, []any{}, list["diagnostics"])
		require.NotEmpty(t, before.Header().Get("ETag"))
		emptyInventory := func() {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id FROM hosts WHERE id >").WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectRollback()
		}
		emptyInventory()
		input := map[string]any{"action": "upsert", "revision": list["revision"], "rule": map[string]any{
			"id": "local-test", "yaml": "product: {kind: hardware, id: local-test, name: Test, vendor: Demo}\n" +
				"rules: [{signal: hostname, operator: exact, pattern: private-pattern}]"}}
		preview := catalogRouteRequest(t, srv, http.MethodPost, localPath+"/preview", configCatalogKey, input)
		proposal := routeObject(t, preview)
		assert.Equal(t, []any{}, proposal["diagnostics"])
		assert.NoDirExists(t, dir)
		confirm := func(key string) *httptest.ResponseRecorder {
			return catalogRouteRequest(t, srv, http.MethodPost, localPath+"/confirm", key,
				map[string]any{"handle": proposal["handle"]})
		}
		if !allow {
			assert.Equal(t, http.StatusForbidden, confirm(configCatalogKey).Code)
			assert.NoDirExists(t, dir)
			require.NoError(t, mock.ExpectationsWereMet())
			continue
		}
		assert.Equal(t, http.StatusConflict, confirm(secondCatalogKey).Code)
		assert.NoDirExists(t, dir)
		emptyInventory()
		saved := routeObject(t, confirm(configCatalogKey))
		assert.NotEqual(t, list["revision"], saved["revision"])
		assert.Equal(t, http.StatusConflict, confirm(configCatalogKey).Code)
		assert.NotEqual(t, before.Header().Get("ETag"), get(productPath).Header().Get("ETag"))
		detail := get(productPath + "/local-test")
		assert.Equal(t, []any{}, routeObject(t, detail)["rules"])
		assert.NotContains(t, detail.Body.String(), "private-pattern")
		// A failed reload reports a diagnostic, preserves the last view and blocks writes.
		require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), []byte("broken"), 0o600))
		failed := routeObject(t, get(localPath))
		assert.Equal(t, saved["revision"], failed["revision"])
		assert.NotEmpty(t, failed["diagnostics"])
		assert.JSONEq(t, detail.Body.String(), get(productPath+"/local-test").Body.String())
		input["revision"] = saved["revision"]
		rec := catalogRouteRequest(t, srv, http.MethodPost, localPath+"/preview", configCatalogKey, input)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.NotContains(t, rec.Body.String(), dir)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestCatalogRoutesRetryOpen(t *testing.T) {
	srv, dir, _ := catalogRouteServer(t, true, true)
	require.NoError(t, os.WriteFile(dir, []byte("invalid directory"), 0o600))
	for _, path := range []string{productPath, productPath + "/wiim-pro"} {
		rec := catalogRouteRequest(t, srv, http.MethodGet, path, configCatalogKey, nil)
		body := routeObject(t, rec)
		assert.Contains(t, rec.Body.String(), "Local rules were not applied.")
		assert.NotEmpty(t, body["diagnostics"])
		assert.Contains(t, rec.Body.String(), "wiim-pro")
		assert.NotContains(t, rec.Body.String(), dir)
	}
	for _, path := range []string{localPath, localPath + "/confirm"} {
		method := http.MethodGet
		if path != localPath {
			method = http.MethodPost
		}
		rec := catalogRouteRequest(t, srv, method, path, configCatalogKey, nil)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.NotContains(t, rec.Body.String(), dir)
	}
	assert.Equal(t, http.StatusOK, catalogRouteRequest(t, srv, http.MethodGet, "/api/v1/version", "", nil).Code)
	require.NoError(t, os.Remove(dir))
	assert.Equal(t, http.StatusOK, catalogRouteRequest(t, srv, http.MethodGet, localPath, configCatalogKey, nil).Code)
	recovered := catalogRouteRequest(t, srv, http.MethodGet, productPath, configCatalogKey, nil)
	assert.NotContains(t, routeObject(t, recovered), "diagnostics")
	assert.NoDirExists(t, dir)
}

func TestCatalogRoutesOpenOnceAfterAuthentication(t *testing.T) {
	srv, dir, _ := catalogRouteServer(t, true, true)
	router := mux.NewRouter()
	opens := 0
	open := func(work, admin string) (*evidencerules.Store, error) {
		opens++
		assert.Equal(t, filepath.Dir(dir), work)
		assert.Equal(t, evidencerules.AdministratorDir, admin)
		return evidencerules.OpenStore(work, t.TempDir())
	}
	srv.setupCatalogRoutes(router, srv.localRules(srv.ruleEvidence(), open))
	require.Zero(t, opens)
	req := httptest.NewRequest(http.MethodGet, "/catalog/products", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Zero(t, opens)
	ctx := context.WithValue(req.Context(), middleware.ConfigKeyIDKey, "example")
	for _, path := range []string{"/catalog/products", "/local-rules", "/catalog/products/wiim-pro"} {
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, opens)
	}
}

func TestCatalogFirstReadSeesRulesInstalledAfterStartup(t *testing.T) {
	srv, dir, _ := catalogRouteServer(t, true, false)
	denied := catalogRouteRequest(t, srv, http.MethodGet, productPath, "", nil)
	require.Equal(t, http.StatusUnauthorized, denied.Code)
	require.NoError(t, os.Mkdir(dir, 0o700))
	data := catalogSample(t, "private-rules.json")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), data, 0o600))
	list := catalogRouteRequest(t, srv, http.MethodGet, productPath, configCatalogKey, nil)
	require.Equal(t, http.StatusOK, list.Code)
	assert.Equal(t, "private, no-cache", list.Header().Get("Cache-Control"))
	assert.Contains(t, list.Body.String(), "local-hifi")
	assert.NotContains(t, list.Body.String(), "sample-phone")
}

func TestCatalogContributionReadsInventoryWithoutOpeningRules(t *testing.T) {
	srv, dir, mock := catalogRouteServer(t, true, false)
	require.NoError(t, os.WriteFile(dir, []byte("invalid directory"), 0o600))
	// The real service must reach the evidence reader even when the rule
	// store is unavailable. A missing service also gives 503 but never begins.
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	rec := catalogRouteRequest(t, srv, http.MethodPost, contributionPath, configCatalogKey, map[string]any{
		"target": uuid.NewString(), "kind": "hardware", "vendor": "Example Labs",
		"product": "Orbit R9", "confirmed_public_identity": true,
	})
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), sql.ErrConnDone.Error())
	require.NoError(t, mock.ExpectationsWereMet())
}
