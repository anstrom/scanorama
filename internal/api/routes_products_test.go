package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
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

// The write routes reach the host repository and sit behind authentication.
func TestHostProductRoutes(t *testing.T) {
	id := uuid.New()
	path := "/api/v1/hosts/" + id.String() + "/product"
	body := map[string]any{"status": "none"}
	srv, _, mock := privateCatalogRouteServer(t, false, false)
	mock.ExpectQuery(`UPDATE hosts`).WithArgs(id, "none", "", "").
		WillReturnRows(sqlmock.NewRows([]string{"product_confirmed_at"}).AddRow(time.Now()))
	saved := catalogRouteRequest(t, srv, http.MethodPut, path, "", body)
	assert.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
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
