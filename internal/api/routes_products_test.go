package api

import (
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
