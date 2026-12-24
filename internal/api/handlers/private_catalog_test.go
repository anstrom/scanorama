package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

type privateCatalogHandlerStub struct {
	lookup  func(context.Context, uuid.UUID) (services.PrivateCatalogLookup, error)
	preview func(context.Context, string, services.PrivateCatalogRequest) (services.PrivateCatalogProposal, error)
}

func (privateCatalogHandlerStub) List() services.PrivateCatalogList {
	return services.PrivateCatalogList{Diagnostics: []products.Diagnostic{
		{Source: products.SourcePrivate, Message: "/private/raw-host-path", Recovery: "Restore a backup."},
	}}
}

func (m privateCatalogHandlerStub) Lookup(ctx context.Context, id uuid.UUID) (services.PrivateCatalogLookup, error) {
	return m.lookup(ctx, id)
}

func (m privateCatalogHandlerStub) Preview(
	ctx context.Context, caller string, request services.PrivateCatalogRequest,
) (services.PrivateCatalogProposal, error) {
	return m.preview(ctx, caller, request)
}

func (privateCatalogHandlerStub) Confirm(context.Context, string, string) error {
	return products.ErrStaleRevision
}

func TestPrivateCatalogHandlerSessionAndLookup(t *testing.T) {
	id := uuid.New()
	stub := privateCatalogHandlerStub{
		lookup: func(_ context.Context, host uuid.UUID) (services.PrivateCatalogLookup, error) {
			assert.Equal(t, id, host)
			return services.PrivateCatalogLookup{
				Revision: "current", Match: services.PrivateProductMatch{ProductID: "local-heater"},
			}, nil
		},
		preview: func(_ context.Context, caller string, req services.PrivateCatalogRequest) (
			services.PrivateCatalogProposal, error,
		) {
			assert.Equal(t, "session:example", caller)
			assert.Equal(t, id, req.TargetHost)
			return services.PrivateCatalogProposal{Handle: "example-preview"}, nil
		},
	}
	handler := NewPrivateCatalogHandler(func() (PrivateCatalogServicer, error) { return stub, nil }, true, true)
	router := mux.NewRouter()
	router.HandleFunc("/private-catalog", handler.List).Methods(http.MethodGet)
	router.HandleFunc("/private-catalog/hosts/{id}", handler.Lookup).Methods(http.MethodGet)
	router.HandleFunc("/private-catalog/preview", handler.Preview).Methods(http.MethodPost)
	router.HandleFunc("/private-catalog/confirm", handler.Confirm).Methods(http.MethodPost)
	session := &auth.SessionInfo{ID: "example", Role: auth.RoleReadonly}
	call := func(method, path, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(payload))
		req = req.WithContext(context.WithValue(req.Context(), middleware.SessionInfoKey, session))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	list := call(http.MethodGet, "/private-catalog", "")
	require.Equal(t, http.StatusOK, list.Code)
	assert.NotContains(t, list.Body.String(), "raw-host-path")
	assert.Contains(t, list.Body.String(), "Restore a backup.")
	assert.Contains(t, list.Body.String(), "Check the catalog file format and permissions")
	lookup := call(http.MethodGet, "/private-catalog/hosts/"+id.String(), "")
	require.Equal(t, http.StatusOK, lookup.Code)
	assert.Contains(t, lookup.Body.String(), `"product_id":"local-heater"`)
	assert.Contains(t, lookup.Body.String(), `"platform_candidates":[]`)
	assert.Contains(t, lookup.Body.String(), `"platforms":[]`)
	preview := call(http.MethodPost, "/private-catalog/preview",
		fmt.Sprintf(`{"revision":"current","action":"rollback","target_host":%q}`, id.String()))
	require.Equal(t, http.StatusOK, preview.Code)
	assert.Contains(t, preview.Body.String(), "example-preview")
	assert.Contains(t, preview.Body.String(), `"diagnostics":[]`)
	confirm := call(http.MethodPost, "/private-catalog/confirm", `{"handle":"example-preview"}`)
	assert.Equal(t, http.StatusForbidden, confirm.Code)
}

func TestPrivateCatalogHandlerInvalidBodyAndSafeErrors(t *testing.T) {
	testErr := fmt.Errorf("raw detail /private/path: %w", products.ErrInvalidPrivateRules)
	stub := privateCatalogHandlerStub{
		lookup: func(context.Context, uuid.UUID) (services.PrivateCatalogLookup, error) {
			return services.PrivateCatalogLookup{}, apierrors.ErrNotFoundWithID("host", uuid.NewString())
		},
		preview: func(_ context.Context, caller string, _ services.PrivateCatalogRequest) (
			services.PrivateCatalogProposal, error,
		) {
			assert.Equal(t, "database-key:example", caller)
			return services.PrivateCatalogProposal{}, testErr
		},
	}
	handler := NewPrivateCatalogHandler(func() (PrivateCatalogServicer, error) { return stub, nil }, true, true)
	router := mux.NewRouter()
	router.HandleFunc("/private-catalog/hosts/{id}", handler.Lookup).Methods(http.MethodGet)
	for _, tc := range []struct {
		id     string
		status int
	}{
		{"invalid", http.StatusBadRequest},
		{uuid.Nil.String(), http.StatusBadRequest},
		{uuid.NewString(), http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, "/private-catalog/hosts/"+tc.id, nil)
		info := &auth.APIKeyInfo{ID: "example"}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, info)))
		assert.Equal(t, tc.status, rec.Code)
	}
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"revision":"current","action":"rollback","bad_field":true}`, http.StatusBadRequest},
		{`{"revision":"current","action":"rollback","target_host":"invalid"}`, http.StatusBadRequest},
		{`{"revision":"current","action":"rollback"}`, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodPost, "/private-catalog/preview", strings.NewReader(test.body))
		info := &auth.APIKeyInfo{ID: "example"}
		req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, info))
		rec := httptest.NewRecorder()
		handler.Preview(rec, req)
		assert.Equal(t, test.status, rec.Code)
		assert.NotContains(t, rec.Body.String(), "/private/path")
	}
}
