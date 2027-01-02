package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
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
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

type catalogStub struct {
	list   func() services.CatalogList
	detail func(string) (services.CatalogDetail, bool)
}

func (s catalogStub) SupportCatalog(context.Context, bool) (db.SupportCatalog, error) {
	return db.SupportCatalog{}, nil
}
func (s catalogStub) List() services.CatalogList                      { return s.list() }
func (s catalogStub) Detail(id string) (services.CatalogDetail, bool) { return s.detail(id) }

type rulesStub struct {
	list    func() services.LocalRuleList
	lookup  func(uuid.UUID) (services.LocalRuleLookup, error)
	preview func(string, services.LocalRuleRequest) (services.LocalRuleProposal, error)
	confirm func(string, string) (string, error)
	report  func(services.RuleContributionRequest) (services.RuleContributionReport, error)
}

func (s rulesStub) List() services.LocalRuleList { return s.list() }
func (s rulesStub) Lookup(_ context.Context, id uuid.UUID) (services.LocalRuleLookup, error) {
	return s.lookup(id)
}
func (s rulesStub) Preview(_ context.Context, caller string, input services.LocalRuleRequest) (
	services.LocalRuleProposal, error,
) {
	return s.preview(caller, input)
}
func (s rulesStub) ConfirmRevision(_ context.Context, caller, handle string) (string, error) {
	return s.confirm(caller, handle)
}
func (s rulesStub) Report(_ context.Context, input services.RuleContributionRequest) (
	services.RuleContributionReport, error,
) {
	return s.report(input)
}

func mockCatalogRouter(h *CatalogHandler) http.Handler {
	r := mux.NewRouter()
	r.HandleFunc("/counts", h.ProductCounts)
	r.HandleFunc("/products", h.ListProducts)
	r.HandleFunc("/products/{id}", h.Product)
	r.HandleFunc("/rules", h.ListRules)
	r.HandleFunc("/hosts/{id}", h.Lookup)
	r.HandleFunc("/preview", h.Preview)
	r.HandleFunc("/confirm", h.Confirm)
	r.HandleFunc("/report", h.Contribution)
	return LimitRequestBody(512)(r)
}

func catalogCall(router http.Handler, path, body, tag string) *httptest.ResponseRecorder {
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("If-None-Match", tag)
	info := &auth.APIKeyInfo{Role: auth.RoleAdmin, ID: "example"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, info))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func catalogJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var obj map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &obj))
	return obj
}

func TestCatalogProducts(t *testing.T) {
	list := services.CatalogList{Revision: "v1"}
	view := catalogStub{
		list: func() services.CatalogList { return list },
		detail: func(id string) (services.CatalogDetail, bool) {
			return services.CatalogDetail{Revision: list.Revision, Product: list.Products[0],
				Recognition: []identity.RecognitionPath{}, Rules: []evidencerules.Rule{},
				StructuredRules: []identity.ProductRule{}}, id == "example"
		},
	}
	r := mockCatalogRouter(&CatalogHandler{AuthEnabled: true,
		Catalog: func() (CatalogReader, error) { return view, nil }})
	empty := catalogCall(r, "/products", "", "")
	assert.Equal(t, []any{}, catalogJSON(t, empty)["products"])
	list.Products = []services.CatalogProduct{{ID: "example", Kind: "os", Name: "Example", Vendor: "Site",
		Parent: "family", Source: "bundled", Aliases: []string{}, Models: []string{}}}
	rec := catalogCall(r, "/products", "", empty.Header().Get("ETag"))
	obj := catalogJSON(t, rec)
	assert.Equal(t, "private, no-cache", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "v1", obj["revision"])
	item := obj["products"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{"id": "example", "kind": "os", "name": "Example", "vendor": "Site",
		"parent": "family", "source": "bundled", "aliases": []any{}, "models": []any{},
		"lifecycle": map[string]any{"mapped": false}}, item)
	tag := rec.Header().Get("ETag")
	require.NotEmpty(t, tag)
	for _, match := range []string{tag, "*", `"different", ` + strings.TrimPrefix(tag, "W/")} {
		cached := catalogCall(r, "/products", "", match)
		assert.Equal(t, http.StatusNotModified, cached.Code)
		assert.Equal(t, "private, no-cache", cached.Header().Get("Cache-Control"))
		assert.Empty(t, cached.Body.String())
	}
	detail := catalogJSON(t, catalogCall(r, "/products/example", "", ""))
	assert.Equal(t, item, detail["product"])
	assert.Equal(t, []any{}, detail["rules"])
	assert.Equal(t, []any{}, detail["structured_rules"])
	assert.Equal(t, []any{}, detail["recognition"])
	assert.Equal(t, http.StatusBadRequest, catalogCall(r, "/products/Bad", "", "").Code)
	assert.Equal(t, http.StatusNotFound, catalogCall(r, "/products/missing", "", "").Code)
}

func TestCatalogLogsSafeOpenFailure(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	r := mockCatalogRouter(&CatalogHandler{AuthEnabled: true, Catalog: func() (CatalogReader, error) {
		return nil, fmt.Errorf("sensitive-path: %w", fs.ErrPermission)
	}})
	rec := catalogCall(r, "/products", "", "")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, logs.String(), "permission denied")
	assert.NotContains(t, logs.String(), "sensitive-path")
	assert.NotContains(t, rec.Body.String(), "sensitive-path")
}

const (
	mockTarget  = "00000000-0000-4000-8000-000000000006"
	mockPreview = `{"revision":"v1","action":"disable","rule_id":"local-example","target_host":"` + mockTarget + `"}`
	mockConfirm = `{"handle":"proposal"}`
	mockReport  = `{"target":"` + mockTarget + `","kind":"hardware","vendor":"Example","product":"Radio",` +
		`"confirmed_public_identity":true}`
)

func rulesRouter(s rulesStub) http.Handler {
	return mockCatalogRouter(&CatalogHandler{AuthEnabled: true, AllowWrites: true, Contributions: s,
		Rules: func() (LocalRuleServicer, error) { return s, nil }})
}

func TestLocalRuleOperations(t *testing.T) {
	r := rulesRouter(rulesStub{
		list: func() services.LocalRuleList {
			return services.LocalRuleList{Revision: "other-writer", Rules: []evidencerules.LocalRule{},
				Products: []evidencerules.ProductEntry{}, Diagnostics: []services.LocalRuleDiagnostic{}}
		},
		lookup: func(id uuid.UUID) (services.LocalRuleLookup, error) {
			assert.Equal(t, mockTarget, id.String())
			return services.LocalRuleLookup{Revision: "v2",
				Identity: identity.HostIdentity{Software: []identity.SoftwareAnswer{}},
				Matches:  []evidencerules.Match{}, Candidates: []evidencerules.Match{},
				Shared:           []evidencerules.SharedMatch{},
				PlatformProducts: []evidencerules.PlatformProduct{}}, nil
		},
		preview: func(caller string, in services.LocalRuleRequest) (services.LocalRuleProposal, error) {
			assert.Equal(t, "database-key:example", caller)
			assert.Equal(t, services.LocalRuleRequest{Action: services.LocalRuleDisable, Revision: "v1",
				RuleID: "local-example", TargetHost: uuid.MustParse(mockTarget)}, in)
			return services.LocalRuleProposal{Handle: "proposal", Changes: []services.LocalRuleChange{},
				Diagnostics: []services.LocalRuleDiagnostic{}}, nil
		},
		confirm: func(caller, handle string) (string, error) {
			assert.Equal(t, "database-key:example", caller)
			assert.Equal(t, "proposal", handle)
			return "v2", nil
		},
		report: func(in services.RuleContributionRequest) (services.RuleContributionReport, error) {
			assert.Equal(t, mockTarget, in.Target.String())
			assert.Equal(t, []string{"Radio"}, in.AcknowledgedNames)
			return services.RuleContributionReport{Decision: "keep-local", LocalNames: []string{"Radio"}}, nil
		},
	})
	list := catalogJSON(t, catalogCall(r, "/rules", "", ""))
	for _, key := range []string{"rules", "products", "diagnostics"} {
		assert.Equal(t, []any{}, list[key])
	}
	assert.Equal(t, false, list["can_rollback"])
	assert.Equal(t, true, list["can_save"])
	lookup := catalogJSON(t, catalogCall(r, "/hosts/"+mockTarget, "", ""))
	for _, key := range []string{"matches", "candidates", "shared", "platform_products"} {
		assert.Equal(t, []any{}, lookup[key])
	}
	assert.Equal(t, []any{}, lookup["identity"].(map[string]any)["software"])
	assert.Equal(t, false, lookup["user_decided"])
	proposal := catalogJSON(t, catalogCall(r, "/preview", mockPreview, ""))
	assert.Equal(t, "proposal", proposal["handle"])
	assert.Equal(t, []any{}, proposal["changes"])
	assert.Equal(t, []any{}, proposal["diagnostics"])
	assert.Equal(t, "v2", catalogJSON(t, catalogCall(r, "/confirm", mockConfirm, ""))["revision"])
	body := strings.TrimSuffix(mockReport, "}") + `,"acknowledged_names":["Radio"]}`
	report := catalogJSON(t, catalogCall(r, "/report", body, ""))
	assert.Equal(t, []any{"Radio"}, report["local_names"])
	assert.NotContains(t, report, "export")
}

func TestCatalogBadInputs(t *testing.T) {
	r := rulesRouter(rulesStub{})
	for path, bodies := range map[string][]string{
		"/hosts/bad": {""}, "/hosts/" + uuid.Nil.String(): {""},
		"/preview": {`{"action":"upsert"}`, `{"revision":"x"}`,
			strings.Replace(mockPreview, mockTarget, uuid.Nil.String(), 1),
			`{"revision":"v1","action":"upsert","rule":{"unknown":true}}`},
		"/confirm": {`{"handle":" "}`, `{"handle":"ok","unknown":true}`},
		"/report": {strings.Replace(mockReport, "hardware", "device", 1),
			strings.Replace(mockReport, "true", "false", 1),
			strings.Replace(mockReport, mockTarget, uuid.Nil.String(), 1), strings.Replace(mockReport, "Radio", " ", 1),
			strings.TrimSuffix(mockReport, "}") + `,"observations":[]}`},
	} {
		for _, body := range bodies {
			assert.Equal(t, http.StatusBadRequest, catalogCall(r, path, body, "").Code, path)
		}
	}
	for path, body := range map[string]string{"/preview": mockPreview, "/confirm": mockConfirm, "/report": mockReport} {
		for _, bad := range []string{"null", "{", body + " {}"} {
			assert.Equal(t, http.StatusBadRequest, catalogCall(r, path, bad, "").Code, path)
		}
		assert.Equal(t, http.StatusRequestEntityTooLarge, catalogCall(r, path, body+strings.Repeat(" ", 512), "").Code)
	}
}

func TestCatalogErrors(t *testing.T) {
	failure := errors.New("sensitive-input")
	unavailable := mockCatalogRouter(&CatalogHandler{AuthEnabled: true, AllowWrites: true,
		Catalog: func() (CatalogReader, error) { return nil, failure },
		Rules:   func() (LocalRuleServicer, error) { return nil, failure }})
	for path, body := range map[string]string{
		"/products": "", "/products/example": "", "/rules": "", "/hosts/" + mockTarget: "",
		"/preview": mockPreview, "/confirm": mockConfirm, "/report": mockReport} {
		rec := catalogCall(unavailable, path, body, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.NotContains(t, rec.Body.String(), failure.Error())
	}
	missing := apierrors.ErrNotFoundWithID("host", mockTarget)
	for _, tc := range []struct {
		path   string
		err    error
		status int
	}{
		{"/preview", evidencerules.ErrInvalidRules, 400}, {"/preview", services.ErrInvalidLocalRuleAction, 400},
		{"/preview", evidencerules.ErrStaleRevision, 409}, {"/preview", evidencerules.ErrNoPreviousRevision, 409},
		{"/preview", services.ErrLocalRulePreviewLimit, 429}, {"/preview", missing, 404}, {"/preview", failure, 503},
		{"/confirm", services.ErrLocalRuleImpactChanged, 409},
		{"/confirm", services.ErrLocalRulePreviewUnavailable, 409},
		{"/confirm", evidencerules.ErrStaleRevision, 409}, {"/confirm", missing, 404}, {"/confirm", failure, 503},
		{"/hosts/" + mockTarget, missing, 404}, {"/hosts/" + mockTarget, failure, 503},
		{"/report", missing, 404}, {"/report", failure, 503},
	} {
		err := fmt.Errorf("sensitive-input: %w", tc.err)
		r := rulesRouter(rulesStub{
			lookup: func(uuid.UUID) (services.LocalRuleLookup, error) { return services.LocalRuleLookup{}, err },
			preview: func(string, services.LocalRuleRequest) (services.LocalRuleProposal, error) {
				return services.LocalRuleProposal{}, err
			},
			confirm: func(string, string) (string, error) { return "", err },
			report: func(services.RuleContributionRequest) (services.RuleContributionReport, error) {
				return services.RuleContributionReport{}, err
			},
		})
		body := map[string]string{"/preview": mockPreview, "/confirm": mockConfirm, "/report": mockReport}[tc.path]
		rec := catalogCall(r, tc.path, body, "")
		assert.Equal(t, tc.status, rec.Code, tc.path)
		assert.NotContains(t, rec.Body.String(), failure.Error())
	}
}

func TestCatalogModelCodeFields(t *testing.T) {
	product := services.CatalogProduct{ID: "example-s1", Kind: "hardware", Name: "Example S1", Vendor: "Example",
		Source: "bundled", Model: "S1", Aliases: []string{}, Models: []string{"S1"}, ModelCodes: []string{"Unit14,2"}}
	view := catalogStub{
		list: func() services.CatalogList {
			return services.CatalogList{Products: []services.CatalogProduct{product}}
		},
		detail: func(string) (services.CatalogDetail, bool) {
			return services.CatalogDetail{Product: product, Recognition: []identity.RecognitionPath{{
				Source: "name", Conditions: []identity.RecognitionCondition{},
				ModelTable: &identity.RecognitionTable{Fallback: "example", Source: "https://example.com/models",
					License: "MIT", Example: "unit-Unit14,2"},
			}}}, true
		},
	}
	r := mockCatalogRouter(&CatalogHandler{AuthEnabled: true,
		Catalog: func() (CatalogReader, error) { return view, nil }})
	item := catalogJSON(t, catalogCall(r, "/products", "", ""))["products"].([]any)[0].(map[string]any)
	assert.Equal(t, "S1", item["model"])
	assert.Equal(t, []any{"Unit14,2"}, item["model_codes"])
	detail := catalogJSON(t, catalogCall(r, "/products/example-s1", "", ""))
	path := detail["recognition"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{"fallback": "example", "source": "https://example.com/models",
		"license": "MIT", "example": "unit-Unit14,2"}, path["model_table"])
}

func TestCatalogProductCounts(t *testing.T) {
	view := catalogStub{list: func() services.CatalogList {
		return services.CatalogList{Products: []services.CatalogProduct{{ID: "example"}, {ID: "absent"}}}
	}}
	h := &CatalogHandler{Catalog: func() (CatalogReader, error) { return view, nil }}
	router := mockCatalogRouter(h)
	get := func() *httptest.ResponseRecorder { return catalogCall(router, "/counts", "", "") }
	assert.Equal(t, http.StatusServiceUnavailable, get().Code)
	h.Counts = func(context.Context, db.SupportCatalog) (map[string]int, error) { return nil, errors.New("failure") }
	assert.Equal(t, http.StatusServiceUnavailable, get().Code)
	h.Counts = func(context.Context, db.SupportCatalog) (map[string]int, error) {
		return map[string]int{"example": 2, "local-private": 3}, nil
	}
	rec := get()
	assert.Equal(t, map[string]any{"example": float64(2)}, catalogJSON(t, rec))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	h.Counts = func(context.Context, db.SupportCatalog) (map[string]int, error) { return nil, nil }
	assert.Empty(t, catalogJSON(t, get()))
	h.AuthEnabled = true
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/counts", http.NoBody))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHostProductFilterValidation(t *testing.T) {
	h := &HostHandler{}
	router := mux.NewRouter()
	router.HandleFunc("/hosts", h.ListHosts)
	for _, query := range []string{"product=", "product=Bad", "product=a&product=b"} {
		assert.Equal(t, http.StatusBadRequest, catalogCall(router, "/hosts?"+query, "", "").Code)
	}
}

func TestRulePreviewNamesHosts(t *testing.T) {
	id := uuid.MustParse(mockTarget)
	stub := rulesStub{preview: func(string, services.LocalRuleRequest) (services.LocalRuleProposal, error) {
		return services.LocalRuleProposal{Hosts: []services.LocalRuleHost{{
			HostID: id, IPAddress: "192.0.2.1", Before: []string{}, After: []string{"Aster R2"},
		}}}, nil
	}}
	call := func(names *services.HostNamer) *httptest.ResponseRecorder {
		h := &CatalogHandler{AuthEnabled: true, Names: names,
			Rules: func() (LocalRuleServicer, error) { return stub, nil }}
		return catalogCall(mockCatalogRouter(h), "/preview", mockPreview, "")
	}
	named := stubHostIdentities{hosts: []*db.Host{ptrNamedHost(id)}}
	proposal := catalogJSON(t, call(services.NewHostNamer(named, nil)))
	host := proposal["hosts"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{
		"host_id": mockTarget, "ip_address": "192.0.2.1", "display_name": "new.example.test",
		"display_name_source": "ptr", "before": []any{}, "after": []any{"Aster R2"},
	}, host)
	failed := call(services.NewHostNamer(stubHostIdentities{err: errors.New("down")}, nil))
	assert.Equal(t, http.StatusServiceUnavailable, failed.Code)
}
