package api

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// A zero value leaves out every optional field in these response types.
// Compare the wire keys with Swagger, including embedded fields.
func TestCatalogRequiredFields(t *testing.T) {
	data, err := os.ReadFile("../../docs/swagger/swagger.json")
	require.NoError(t, err)
	var spec struct {
		Definitions map[string]struct{ Required []string }
	}
	require.NoError(t, json.Unmarshal(data, &spec))
	for name, value := range map[string]any{
		"evidencerules.ProductEntry":      evidencerules.ProductEntry{},
		"evidencerules.Match":             evidencerules.Match{},
		"services.LocalRuleLookup":        services.LocalRuleLookup{},
		"services.LocalRuleOutcome":       services.LocalRuleOutcome{},
		"evidencerules.Evidence":          evidencerules.Evidence{},
		"evidencerules.SharedMatch":       evidencerules.SharedMatch{},
		"evidencerules.PlatformProduct":   evidencerules.PlatformProduct{},
		"evidencerules.ContributionPatch": evidencerules.ContributionPatch{},
		"evidencerules.ContributionFile":  evidencerules.ContributionFile{},
		"identity.RecognitionPath":        identity.RecognitionPath{},
		"identity.RecognitionCondition":   identity.RecognitionCondition{},
		"identity.RecognitionTable":       identity.RecognitionTable{},
		"identity.ProductRule":            identity.ProductRule{},
		"services.LocalRuleList":          services.LocalRuleList{},
	} {
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(encoded, &fields))
		assert.ElementsMatch(t, slices.Collect(maps.Keys(fields)), spec.Definitions[name].Required, name)
	}
}

// Exercise the real service-to-HTTP boundary with the recorded synthetic inventory.
type catalogInventory struct {
	Hosts []struct {
		ID           uuid.UUID                   `json:"id"`
		Observations []evidencerules.Observation `json:"observations"`
		UserDecided  bool                        `json:"user_decided"`
		Names        []string                    `json:"names"`
	} `json:"hosts"`
}

func (i *catalogInventory) HostIDs(_ context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(i.Hosts))
	for _, host := range i.Hosts {
		if bytes.Compare(host.ID[:], after[:]) > 0 && len(ids) < limit {
			ids = append(ids, host.ID)
		}
	}
	return ids, nil
}

func (i *catalogInventory) RuleEvidence(_ context.Context, ids []uuid.UUID, _ time.Time) (
	map[uuid.UUID]services.HostRuleEvidence, error,
) {
	result := make(map[uuid.UUID]services.HostRuleEvidence)
	for _, id := range ids {
		for _, host := range i.Hosts {
			if host.ID == id {
				result[id] = services.HostRuleEvidence{Observations: host.Observations,
					UserDecided: host.UserDecided, Names: host.Names}
			}
		}
	}
	return result, nil
}

func (i *catalogInventory) RuleInputs(ctx context.Context, ids []uuid.UUID, at time.Time) (
	*db.ResolverPage, map[uuid.UUID]services.HostRuleEvidence, error,
) {
	hosts, err := i.RuleEvidence(ctx, ids, at)
	page := &db.ResolverPage{
		At:    time.Date(2026, time.January, 2, 12, 30, 0, 0, time.UTC),
		Hosts: make(map[uuid.UUID]*identity.ResolverInput),
	}
	for id, host := range hosts {
		input := &identity.ResolverInput{}
		if len(host.Observations) > 0 {
			input.Host.Address = host.Observations[0].Subject.Address
		}
		page.Hosts[id] = input
	}
	return page, hosts, err
}

func catalogSample(t *testing.T, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "fixtures", "localrules", file))
	require.NoError(t, err)
	return data
}

func compareCatalogSample(t *testing.T, file string, actual any) {
	t.Helper()
	data, err := json.Marshal(actual)
	require.NoError(t, err)
	assert.JSONEq(t, string(catalogSample(t, file)), string(data), file)
}

type unnamedHosts struct{}

func (unnamedHosts) ListHostIdentities(context.Context, []uuid.UUID) ([]*db.Host, error) {
	return nil, nil
}

func (unnamedHosts) ListHostNames(context.Context, *db.HostFilters) ([]*db.Host, error) {
	return nil, nil
}

type sampleCall func(path string, input map[string]any) map[string]any

func sampleCatalogRoutes(t *testing.T, inventory *catalogInventory) sampleCall {
	t.Helper()
	require.NoError(t, json.Unmarshal(catalogSample(t, "inventory.json"), inventory))
	work, admin := t.TempDir(), t.TempDir()
	dir := filepath.Join(work, "products.d")
	require.NoError(t, os.Mkdir(dir, 0o700))
	bundle, err := evidencerules.LoadBundled()
	require.NoError(t, err)
	dsm, ok := bundle.Product("synology-dsm")
	require.True(t, ok)
	site := bytes.ReplaceAll(catalogSample(t, "administrator-rules.json"),
		[]byte("sample-version"), []byte(dsm.Version))
	require.NoError(t, os.WriteFile(filepath.Join(admin, "rules.json"), site, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), catalogSample(t, "private-rules.json"), 0o600))
	store, err := evidencerules.OpenStore(work, admin)
	require.NoError(t, err)
	rules := services.NewLocalRuleService(store, inventory)
	router := mux.NewRouter()
	registerCatalogRoutes(router, &handlers.CatalogHandler{AuthEnabled: true,
		Rules:         func() (handlers.LocalRuleServicer, error) { return rules, nil },
		Names:         services.NewHostNamer(unnamedHosts{}, nil),
		Contributions: services.NewRuleContributionService(inventory)})
	return func(path string, input map[string]any) map[string]any {
		t.Helper()
		method := http.MethodGet
		if input != nil {
			method = http.MethodPost
		}
		body, err := json.Marshal(input)
		require.NoError(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), middleware.ConfigKeyIDKey, "sample")))
		return routeObject(t, rec)
	}
}

func TestCatalogHTTPRuleSamples(t *testing.T) {
	var inventory catalogInventory
	call := sampleCatalogRoutes(t, &inventory)
	list := call("/local-rules", nil)
	rev := list["revision"]
	require.NotEmpty(t, rev)
	list["revision"] = "sample-revision"
	// The fixture omits bundled entries that are not overridden.
	selected := make([]any, 0)
	for _, row := range list["products"].([]any) {
		p := row.(map[string]any)
		if p["source"] != "bundled" || p["overridden_by"] != nil {
			p["version"] = "sample-version"
			selected = append(selected, p)
		}
	}
	list["products"] = selected
	compareCatalogSample(t, "list.json", list)
	lookups := make([]any, 0, len(inventory.Hosts))
	for _, host := range inventory.Hosts {
		out := call("/local-rules/hosts/"+host.ID.String(), nil)
		assert.Equal(t, rev, out["revision"])
		out["revision"] = "sample-revision"
		for _, row := range out["platform_products"].([]any) {
			row.(map[string]any)["version"] = "sample-version"
		}
		lookups = append(lookups, out)
	}
	compareCatalogSample(t, "lookup.json", lookups)
	preview := call("/local-rules/preview", map[string]any{"revision": rev, "action": "upsert",
		"target_host": inventory.Hosts[5].ID, "rule": map[string]any{"id": "local-r9",
			"yaml": "product: {kind: hardware, id: local-r9, name: Sample local-r9, vendor: Example Labs}\n" +
				"rules: [{signal: http_title, operator: exact, pattern: Example Labs Orbit R9}]"}})
	assert.Equal(t, rev, preview["revision"])
	assert.NotEmpty(t, preview["handle"])
	_, err := time.Parse(time.RFC3339, preview["expires_at"].(string))
	require.NoError(t, err)
	preview["revision"], preview["handle"] = "sample-revision", "sample-handle"
	preview["expires_at"] = "2026-01-02T12:35:00Z"
	compareCatalogSample(t, "preview.json", preview)
}

func TestCatalogHTTPContributionSample(t *testing.T) {
	var inventory catalogInventory
	call := sampleCatalogRoutes(t, &inventory)
	const path = "/catalog/contributions/preview"
	input := map[string]any{"target": inventory.Hosts[5].ID, "kind": "hardware", "vendor": "Example Labs",
		"product": "Orbit R9", "confirmed_public_identity": true}
	report := call(path, input)
	public := report["export"].(map[string]any)
	inventory.Hosts[1].Names = []string{"Orbit-R9.example"}
	refused := call(path, input)
	assert.Equal(t, "keep-local", refused["decision"])
	assert.Equal(t, []any{"Orbit R9"}, refused["local_names"])
	assert.NotContains(t, refused, "export")
	input["acknowledged_names"] = []string{"wrong"}
	assert.NotContains(t, call(path, input), "export")
	input["acknowledged_names"] = refused["local_names"]
	accepted := call(path, input)
	assert.Equal(t, public, accepted["export"], "a host name or acknowledgment must not enter the files")
	patch := public["patch"].(map[string]any)
	patch["base_rules_hash"], patch["candidate_rules_hash"] = "sample-base-hash", "sample-candidate-hash"
	compareCatalogSample(t, "contribution.json", report)
}

func TestLocalModelTableHTTPPreviewSample(t *testing.T) {
	var inventory catalogInventory
	call := sampleCatalogRoutes(t, &inventory)
	list := call("/local-rules", nil)
	var expected struct {
		Changes []struct{ After map[string]any }
	}
	require.NoError(t, json.Unmarshal(catalogSample(t, "model-table-preview.json"), &expected))
	preview := call("/local-rules/preview", map[string]any{
		"revision": list["revision"], "action": "upsert",
		"target_host": inventory.Hosts[6].ID, "rule": expected.Changes[0].After,
	})
	assert.Equal(t, list["revision"], preview["revision"])
	assert.NotEmpty(t, preview["handle"])
	preview["revision"], preview["handle"] = "sample-revision", "sample-handle"
	preview["expires_at"] = "2026-01-02T12:35:00Z"
	compareCatalogSample(t, "model-table-preview.json", preview)
}
