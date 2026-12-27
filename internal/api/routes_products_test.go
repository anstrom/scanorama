package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

func TestProductsRouteIsolation(t *testing.T) {
	const path = "/api/v1/products"
	srv, dir, _ := privateCatalogRouteServer(t, false, false)
	public := catalogRouteRequest(t, srv, http.MethodGet, path, "", nil)
	require.Equal(t, http.StatusOK, public.Code)
	assert.NoDirExists(t, dir)
	srv, _, mock := privateCatalogRouteServer(t, true, true)
	before := catalogRouteRequest(t, srv, http.MethodGet, path, configCatalogKey, nil)
	require.Equal(t, http.StatusOK, before.Code)
	assert.JSONEq(t, public.Body.String(), before.Body.String())
	mock.ExpectQuery(`GROUP BY h.id, h.last_seen`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	preview := previewCatalogRoute(t, srv)
	saved := catalogRouteRequest(t, srv, http.MethodPost, privateCatalogPath+"/confirm", configCatalogKey,
		map[string]any{"handle": preview["handle"]})
	require.Equal(t, http.StatusOK, saved.Code)
	private := catalogRouteRequest(t, srv, http.MethodGet, path, configCatalogKey, nil)
	require.Equal(t, http.StatusOK, private.Code)
	assert.Contains(t, private.Body.String(), "local-example")
	assert.NotContains(t, private.Body.String(), "home-heater")
	denied := catalogRouteRequest(t, srv, http.MethodGet, path, "", nil)
	assert.Equal(t, http.StatusUnauthorized, denied.Code)
	assert.NotContains(t, denied.Body.String(), "local-example")
	require.NoError(t, mock.ExpectationsWereMet())
}

// A rule that an upgrade made invalid is reported next to the rules that apply.
func TestProductsRouteReportsRejectedRules(t *testing.T) {
	const rule = "schema_version: %d\nkind: product\nid: %s\nname: Example\nmanufacturer: Local\n" +
		"provenance: Test rule.\nrules:\n" +
		"  - {signal: http_title, operator: exact, pattern: Example, strength: strong}\n"
	srv, dir, _ := privateCatalogRouteServer(t, true, false)
	data, err := json.Marshal(map[string]any{"format": 1, "generation": 1, "rules": []map[string]any{
		{"id": "local-broken", "yaml": fmt.Sprintf(rule, 99, "local-broken")},
		{"id": "local-valid", "yaml": fmt.Sprintf(rule, 1, "local-valid")},
	}})
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "catalog.json"), data, 0o600))

	rec := catalogRouteRequest(t, srv, http.MethodGet, "/api/v1/products", configCatalogKey, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"id":"local-valid"`)
	assert.NotContains(t, rec.Body.String(), `"id":"local-broken"`)
	var list map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	diagnostics := list["diagnostics"].([]any)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "local-broken: unsupported schema_version", diagnostics[0].(map[string]any)["message"])
}

// The write routes reach the host repository and sit behind authentication.
func TestHostProductRoutes(t *testing.T) {
	id := uuid.New()
	path := "/api/v1/hosts/" + id.String() + "/product"
	body := map[string]any{"status": "confirmed", "product_id": "devialet", "model": "Phantom 108 dB"}
	srv, _, mock := privateCatalogRouteServer(t, false, false)
	mock.ExpectQuery(`UPDATE hosts`).WithArgs(id, "confirmed", "devialet", "", "Phantom 108 dB").
		WillReturnRows(sqlmock.NewRows([]string{"product_confirmed_at"}).AddRow(time.Now()))
	saved := catalogRouteRequest(t, srv, http.MethodPut, path, "", body)
	assert.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	assert.Contains(t, saved.Body.String(), `"model":"Phantom 108 dB"`)
	mock.ExpectExec(`SET product_confirmation_status = NULL`).WithArgs(id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	cleared := catalogRouteRequest(t, srv, http.MethodDelete, path, "", nil)
	assert.Equal(t, http.StatusNoContent, cleared.Code, cleared.Body.String())
	require.NoError(t, mock.ExpectationsWereMet())

	srv, _, mock = privateCatalogRouteServer(t, true, false)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		denied := catalogRouteRequest(t, srv, method, path, "", body)
		assert.Equal(t, http.StatusUnauthorized, denied.Code, method)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostProductRouteSessionPermissions(t *testing.T) {
	const issuer = "https://idp.example/tenant"
	const token = "product-test-session"
	id := uuid.New()
	path := "/api/v1/hosts/" + id.String() + "/product"
	body := []byte(`{"status":"confirmed","product_id":"devialet","model":"Phantom 108 dB"}`)
	srv, _, mock := privateCatalogRouteServer(t, true, false)
	srv.authenticator.WithOIDCIssuer(issuer)
	for _, tc := range []struct {
		role   string
		status int
	}{
		{auth.RoleReadonly, http.StatusForbidden},
		{auth.RoleOperator, http.StatusForbidden},
		{auth.RoleAdmin, http.StatusOK},
	} {
		t.Run(tc.role, func(t *testing.T) {
			now := time.Now()
			mock.ExpectQuery(`FROM ui_sessions`).WithArgs(sqlmock.AnyArg(), auth.HashToken(token)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "api_key_id", "name", "config_key_hash", "oidc_issuer",
					"oidc_subject", "display_name", "preferred_username", "role", "created_at", "expires_at"}).
					AddRow(uuid.NewString(), nil, nil, nil, issuer, "test-user", "Test User", nil,
						tc.role, now, now.Add(time.Hour)))
			if tc.role == auth.RoleAdmin {
				mock.ExpectQuery(`UPDATE hosts`).WithArgs(id, "confirmed", "devialet", "", "Phantom 108 dB").
					WillReturnRows(sqlmock.NewRows([]string{"product_confirmed_at"}).AddRow(now))
			}
			req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
			rec := httptest.NewRecorder()
			srv.GetRouter().ServeHTTP(rec, req)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
