package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/products"
)

func TestProductsHandler(t *testing.T) {
	id := uuid.New()
	path := "/hosts/" + id.String() + "/products"
	h := ProductsHandler{Catalog: products.LoadEmbedded}
	router := mux.NewRouter()
	router.HandleFunc("/products", h.List)
	router.HandleFunc("/hosts/{id}/products", h.Host)
	request := func(url string, status int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		require.Equal(t, status, rec.Code, rec.Body.String())
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.NotContains(t, rec.Body.String(), "sensitive")
		var result map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		return result
	}
	list := request("/products", 200)
	assert.Equal(t, float64(products.SchemaVersion), list["schema_version"])
	assert.NotEmpty(t, list["catalog_version"])
	rows := list["products"].([]any)
	require.NotEmpty(t, rows)
	row := rows[0].(map[string]any)
	require.Len(t, row, 7)
	for _, key := range []string{"id", "name", "kind", "manufacturer", "aliases", "signals", "capabilities"} {
		assert.NotNil(t, row[key])
	}
	request("/hosts/bad/products", 400)
	var loadErr error
	signals := products.Signals{}
	h.Signals = func(_ context.Context, host uuid.UUID) (products.Signals, error) {
		require.Equal(t, id, host)
		return signals, loadErr
	}
	assert.Equal(t, map[string]any{"product_id": "", "ambiguous": false, "candidates": []any{}, "platforms": []any{},
		"platform_candidates": []any{}}, request(path, 200))
	signals["os_text"] = []string{"Synology DiskStation sensitive"}
	signals["http_server"] = []string{"Linkplay/2.0"}
	result := request(path, 200)
	assert.Equal(t, "synology-dsm", result["product_id"])
	assert.Equal(t, []any{map[string]any{"name": "DiskStation Manager", "id": "synology-dsm",
		"signals": []any{"os_text"}}}, result["candidates"])
	assert.Equal(t, []any{map[string]any{"name": "Linkplay", "id": "linkplay",
		"signals": []any{"http_server"}}}, result["platforms"])
	assert.Equal(t, []any{}, result["platform_candidates"])
	delete(signals, "os_text")
	result = request(path, 200)
	assert.Equal(t, "", result["product_id"])
	assert.Equal(t, []any{map[string]any{"id": "wiim-pro", "name": "WiiM Pro", "manufacturer": "WiiM",
		"platforms": []any{"linkplay"}}}, result["platform_candidates"])
	loadErr = apierrors.ErrNotFoundWithID("host", id.String())
	request(path, 404)
	loadErr = errors.New("sensitive")
	request(path, 500)
	h.Catalog = func() (*products.Catalog, error) { return &products.Catalog{}, nil }
	assert.Equal(t, []any{}, request("/products", 200)["products"])
	h.Catalog = func() (*products.Catalog, error) { return nil, loadErr }
	request("/products", 503)
	request(path, 503)
	h.AuthEnabled = true
	request("/products", 401)
	request(path, 401)
}
