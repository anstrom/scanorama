package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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
	assert.Equal(t, []any{}, list["diagnostics"])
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

func TestProductsHandlerListDiagnostics(t *testing.T) {
	h := ProductsHandler{Catalog: products.LoadEmbedded, Diagnostics: func() []products.Diagnostic {
		return []products.Diagnostic{
			{Source: products.SourcePrivate, Message: "replaces a built-in entry"},
			{Source: products.SourcePrivate, Message: "sensitive YAML", Recovery: "Revise the rule."},
		}
	}}
	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/products", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "sensitive")
	rows := decodeObject(t, rec)["diagnostics"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, map[string]any{"source": "private", "message": "replaces a built-in entry"}, rows[0])
	rejected := rows[1].(map[string]any)
	assert.Equal(t, "Revise the rule.", rejected["recovery"])
	assert.NotEmpty(t, rejected["message"])
}

type mockHostProductStore struct {
	getFn   func(context.Context, uuid.UUID) (*db.HostProductConfirmation, error)
	setFn   func(context.Context, uuid.UUID, db.HostProductConfirmation) (*db.HostProductConfirmation, error)
	clearFn func(context.Context, uuid.UUID) error
}

func (m *mockHostProductStore) GetHostProductConfirmation(
	ctx context.Context, id uuid.UUID,
) (*db.HostProductConfirmation, error) {
	return m.getFn(ctx, id)
}

func (m *mockHostProductStore) SetHostProductConfirmation(
	ctx context.Context, id uuid.UUID, answer db.HostProductConfirmation,
) (*db.HostProductConfirmation, error) {
	return m.setFn(ctx, id, answer)
}

func (m *mockHostProductStore) ClearHostProductConfirmation(ctx context.Context, id uuid.UUID) error {
	return m.clearFn(ctx, id)
}

var answeredAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func hostProductRequest(
	t *testing.T, h *ProductsHandler, method, path, body string,
) *httptest.ResponseRecorder {
	t.Helper()
	router := mux.NewRouter()
	router.HandleFunc("/hosts/{id}/products", h.Host).Methods(http.MethodGet)
	router.HandleFunc("/hosts/{id}/product", h.SetHostProduct).Methods(http.MethodPut)
	router.HandleFunc("/hosts/{id}/product", h.ClearHostProduct).Methods(http.MethodDelete)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func decodeObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

func TestProductsHandlerSetHostProduct(t *testing.T) {
	id := uuid.New()
	path := "/hosts/" + id.String() + "/product"
	longModel := strings.Repeat("ø", maxHostProductModelLength)
	for _, tc := range []struct {
		name, body string
		saved      db.HostProductConfirmation
		want       map[string]any
	}{
		{
			"confirmed",
			`{"status":"confirmed","product_id":"wiim-pro","reason":"  on the box "}`,
			db.HostProductConfirmation{Status: "confirmed", ProductID: "wiim-pro", Reason: "on the box"},
			map[string]any{"status": "confirmed", "product_id": "wiim-pro", "product_name": "WiiM Pro",
				"manufacturer": "WiiM", "reason": "on the box", "confirmed_at": "2026-12-01T10:00:00Z"},
		},
		{
			"model at the Unicode length limit",
			`{"status":"confirmed","product_id":"devialet","model":" \u2003` + longModel + `\u202f "}`,
			db.HostProductConfirmation{Status: "confirmed", ProductID: "devialet", Model: longModel},
			map[string]any{"status": "confirmed", "product_id": "devialet", "product_name": "Devialet",
				"manufacturer": "Devialet", "model": longModel, "reason": "", "confirmed_at": "2026-12-01T10:00:00Z"},
		},
		{
			"none of these with a blank model", `{"status":"none","model":" \u202f "}`,
			db.HostProductConfirmation{Status: "none"},
			map[string]any{"status": "none", "product_id": "", "product_name": "",
				"manufacturer": "", "reason": "", "confirmed_at": "2026-12-01T10:00:00Z"},
		},
		{
			"do not know", `{"status":"unknown","reason":"` + strings.Repeat("x", maxOverrideReasonLength) + `"}`,
			db.HostProductConfirmation{Status: "unknown", Reason: strings.Repeat("x", maxOverrideReasonLength)},
			map[string]any{"status": "unknown", "product_id": "", "product_name": "", "manufacturer": "",
				"reason": strings.Repeat("x", maxOverrideReasonLength), "confirmed_at": "2026-12-01T10:00:00Z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &ProductsHandler{Catalog: products.LoadEmbedded, Confirmations: &mockHostProductStore{
				setFn: func(_ context.Context, host uuid.UUID, answer db.HostProductConfirmation) (
					*db.HostProductConfirmation, error,
				) {
					assert.Equal(t, id, host)
					assert.Equal(t, tc.saved, answer)
					answer.ConfirmedAt = answeredAt
					return &answer, nil
				},
			}}
			rec := hostProductRequest(t, h, http.MethodPut, path, tc.body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			assert.Equal(t, tc.want, decodeObject(t, rec))
		})
	}
}

func TestProductsHandlerSetHostProductRejectsBadInput(t *testing.T) {
	path := "/hosts/" + uuid.NewString() + "/product"
	// The store has no functions: a request that reached it would panic.
	h := &ProductsHandler{Catalog: products.LoadEmbedded, Confirmations: &mockHostProductStore{}}
	for name, body := range map[string]string{
		"no body":             ``,
		"not JSON":            `{`,
		"unknown field":       `{"status":"none","device_type":"nas"}`,
		"no status":           `{}`,
		"bad status":          `{"status":"maybe"}`,
		"missing product":     `{"status":"confirmed"}`,
		"unknown product":     `{"status":"confirmed","product_id":"no-such-product"}`,
		"platform ID":         `{"status":"confirmed","product_id":"linkplay"}`,
		"product with none":   `{"status":"none","product_id":"wiim-pro"}`,
		"product with unsure": `{"status":"unknown","product_id":"wiim-pro"}`,
		"long reason":         `{"status":"none","reason":"` + strings.Repeat("x", maxOverrideReasonLength+1) + `"}`,
		"NUL in reason":       `{"status":"none","reason":"a\u0000b"}`,
		"model with none":     `{"status":"none","model":"Phantom"}`,
		"model with unknown":  `{"status":"unknown","model":"Phantom"}`,
		"model is a number":   `{"status":"confirmed","product_id":"devialet","model":108}`,
		"long model": `{"status":"confirmed","product_id":"devialet","model":"` +
			strings.Repeat("ø", maxHostProductModelLength+1) + `"}`,
		"NUL in model":         `{"status":"confirmed","product_id":"devialet","model":"a\u0000b"}`,
		"Unicode control":      `{"status":"confirmed","product_id":"devialet","model":"a\u0085b"}`,
		"control at model end": `{"status":"confirmed","product_id":"devialet","model":"Phantom\n"}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := hostProductRequest(t, h, http.MethodPut, path, body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := hostProductRequest(t, h, method, "/hosts/bad/product", `{"status":"none"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code, method)
	}
}

func TestProductsHandlerClearHostProduct(t *testing.T) {
	id := uuid.New()
	h := &ProductsHandler{
		// Clearing works while the catalog is unavailable.
		Catalog: func() (*products.Catalog, error) { return nil, errors.New("broken") },
		Confirmations: &mockHostProductStore{clearFn: func(_ context.Context, host uuid.UUID) error {
			assert.Equal(t, id, host)
			return nil
		}},
	}
	rec := hostProductRequest(t, h, http.MethodDelete, "/hosts/"+id.String()+"/product", "")
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.String())
}

func TestProductsHandlerHostProductStoreErrors(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"missing host", apierrors.ErrNotFoundWithID("host", id.String()), http.StatusNotFound},
		{"failure", errors.New("sensitive"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &ProductsHandler{
				Catalog: products.LoadEmbedded,
				Signals: func(context.Context, uuid.UUID) (products.Signals, error) { return products.Signals{}, nil },
				Confirmations: &mockHostProductStore{
					getFn: func(context.Context, uuid.UUID) (*db.HostProductConfirmation, error) {
						return nil, tc.err
					},
					setFn: func(context.Context, uuid.UUID, db.HostProductConfirmation) (
						*db.HostProductConfirmation, error,
					) {
						return nil, tc.err
					},
					clearFn: func(context.Context, uuid.UUID) error { return tc.err },
				},
			}
			base := "/hosts/" + id.String()
			for _, rec := range []*httptest.ResponseRecorder{
				hostProductRequest(t, h, http.MethodGet, base+"/products", ""),
				hostProductRequest(t, h, http.MethodPut, base+"/product", `{"status":"none"}`),
				hostProductRequest(t, h, http.MethodDelete, base+"/product", ""),
			} {
				assert.Equal(t, tc.status, rec.Code, rec.Body.String())
				assert.NotContains(t, rec.Body.String(), "sensitive")
			}
		})
	}
}

func TestProductsHandlerHostProductUnavailable(t *testing.T) {
	path := "/hosts/" + uuid.NewString() + "/product"
	h := &ProductsHandler{Catalog: products.LoadEmbedded}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := hostProductRequest(t, h, method, path, `{"status":"none"}`)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, method)
	}
	h.AuthEnabled = true
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := hostProductRequest(t, h, method, path, `{"status":"none"}`)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, method)
	}
}

// A user's answer is added next to the automatic match and changes none of it,
// also when it contradicts the evidence or names a product that is gone.
func TestProductsHandlerHostKeepsAutomaticMatch(t *testing.T) {
	path := "/hosts/" + uuid.NewString() + "/products"
	var stored *db.HostProductConfirmation
	h := &ProductsHandler{
		Catalog: products.LoadEmbedded,
		Signals: func(context.Context, uuid.UUID) (products.Signals, error) {
			return products.Signals{"http_server": []string{"Linkplay/2.0"}}, nil
		},
		Confirmations: &mockHostProductStore{getFn: func(context.Context, uuid.UUID) (
			*db.HostProductConfirmation, error,
		) {
			return stored, nil
		}},
	}
	get := func() map[string]any {
		rec := hostProductRequest(t, h, http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeObject(t, rec)
	}
	automatic := get()
	assert.NotContains(t, automatic, "user_product")

	for _, tc := range []struct {
		productID, name, manufacturer, model string
	}{
		{"synology-dsm", "DiskStation Manager", "Synology", ""},
		{"devialet", "Devialet", "Devialet", "Phantom 108 dB"},
		{"local-removed", "", "", "Local model"},
	} {
		stored = &db.HostProductConfirmation{
			Status: "confirmed", ProductID: tc.productID, Model: tc.model, ConfirmedAt: answeredAt,
		}
		answered := get()
		want := map[string]any{"status": "confirmed", "product_id": tc.productID,
			"product_name": tc.name, "manufacturer": tc.manufacturer, "reason": "",
			"confirmed_at": "2026-12-01T10:00:00Z"}
		if tc.model != "" {
			want["model"] = tc.model
		}
		assert.Equal(t, want, answered["user_product"])
		delete(answered, "user_product")
		assert.Equal(t, automatic, answered)
	}
}

// The legacy browser treats every model label as a hostname rule. Freeze the
// complete wire list at dcb4240e, including order, until that consumer retires.
func TestBundledProductModelLabels(t *testing.T) {
	data, err := os.ReadFile("testdata/products-models.json")
	require.NoError(t, err)
	var want map[string][]string
	require.NoError(t, json.Unmarshal(data, &want))
	rec := httptest.NewRecorder()
	h := ProductsHandler{Catalog: products.LoadEmbedded}
	h.List(rec, httptest.NewRequest(http.MethodGet, "/products", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Products []struct {
			ID     string          `json:"id"`
			Models json.RawMessage `json:"models"`
		} `json:"products"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	got := make(map[string][]string)
	for _, p := range body.Products {
		if p.Models != nil {
			var labels []string
			require.NoError(t, json.Unmarshal(p.Models, &labels))
			got[p.ID] = labels
		}
	}
	require.Equal(t, want, got)
}
