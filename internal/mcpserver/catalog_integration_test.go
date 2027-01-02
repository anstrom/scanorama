package mcpserver

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// Only the inventory is synthetic. Exercise the same REST, authentication,
// preview and filesystem boundaries a local MCP client uses.
type catalogInventory struct{}

func (catalogInventory) HostIDs(_ context.Context, after uuid.UUID, _ int) ([]uuid.UUID, error) {
	if after != uuid.Nil {
		return []uuid.UUID{}, nil
	}
	return []uuid.UUID{uuid.MustParse(testHostID)}, nil
}

func (catalogInventory) RuleEvidence(_ context.Context, ids []uuid.UUID, at time.Time) (
	map[uuid.UUID]services.HostRuleEvidence, error,
) {
	out := make(map[uuid.UUID]services.HostRuleEvidence, len(ids))
	for _, id := range ids {
		out[id] = services.HostRuleEvidence{UserDecided: true, Observations: []evidencerules.Observation{{
			ID: "sample", Subject: identity.Subject{Scope: "local", HostID: id.String(),
				Address: "192.0.2.1", Transport: "tcp", Port: 80},
			ObservedAt: at, Source: "http", Signals: evidencerules.Signals{"http_title": {"Studio player"}},
		}}}
	}
	return out, nil
}

func (i catalogInventory) RuleInputs(ctx context.Context, ids []uuid.UUID, at time.Time) (
	*db.ResolverPage, map[uuid.UUID]services.HostRuleEvidence, error,
) {
	hosts, err := i.RuleEvidence(ctx, ids, at.Truncate(24*time.Hour))
	page := &db.ResolverPage{At: at, Hosts: make(map[uuid.UUID]*identity.ResolverInput)}
	for id, host := range hosts {
		page.Hosts[id] = &identity.ResolverInput{
			Host: identity.HostFacts{Address: host.Observations[0].Subject.Address},
		}
	}
	return page, hosts, err
}

type unnamedHosts struct{}

func (unnamedHosts) ListHostIdentities(context.Context, []uuid.UUID) ([]*db.Host, error) {
	return nil, nil
}

func (unnamedHosts) ListHostNames(context.Context, *db.HostFilters) ([]*db.Host, error) {
	return nil, nil
}

func catalogAPI(t *testing.T, dir string, allowWrites bool) http.Handler {
	t.Helper()
	store, err := evidencerules.OpenStore(dir, "")
	require.NoError(t, err)
	svc := services.NewLocalRuleService(store, catalogInventory{})
	h := handlers.CatalogHandler{AuthEnabled: true, AllowWrites: allowWrites,
		Rules:   func() (handlers.LocalRuleServicer, error) { return svc, nil },
		Catalog: func() (handlers.CatalogReader, error) { return svc.ActiveCatalog() },
		Names:   services.NewHostNamer(unnamedHosts{}, nil),
	}
	a := auth.NewAuthenticator(true, []string{testKey}, nil)
	r := mux.NewRouter()
	r.Use(middleware.AuthenticationWith(a, slog.Default()))
	r.HandleFunc(apiPrefix+"/auth/session", handlers.NewAuthSessionHandler(a, slog.Default()).GetSession)
	base := apiPrefix + localRulesPath
	r.HandleFunc(apiPrefix+productsPath, h.ListProducts).Methods(http.MethodGet)
	r.HandleFunc(apiPrefix+productsPath+"/{id}", h.Product).Methods(http.MethodGet)
	r.HandleFunc(base, h.ListRules).Methods(http.MethodGet)
	r.HandleFunc(base+"/hosts/{id}", h.Lookup).Methods(http.MethodGet)
	r.HandleFunc(base+"/preview", h.Preview).Methods(http.MethodPost)
	r.HandleFunc(base+"/confirm", h.Confirm).Methods(http.MethodPost)
	return r
}

func TestLocalRuleSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	opts := Options{AllowCatalogWrites: true}
	cs := connect(t, catalogAPI(t, dir, true), opts)
	invoke := func(name string, args map[string]any) map[string]any {
		t.Helper()
		return withNotice(t, call(t, cs, name, args))["user_supplied"].(map[string]any)
	}
	match := func() any {
		t.Helper()
		out := invoke("lookup_local_rules", map[string]any{"host_id": testHostID})
		require.True(t, out["user_decided"].(bool))
		matches := out["matches"].([]any)
		if len(matches) == 0 {
			return nil
		}
		return matches[0].(map[string]any)["product_id"]
	}
	const ruleID = "local-studio-player"
	const definition = `product: {kind: hardware, id: local-studio-player, vendor: Example, name: Studio player}
rules:
  - {signal: http_title, operator: exact, pattern: Studio player}
`
	list := invoke("list_local_rules", map[string]any{})
	draft := invoke(previewTool, map[string]any{
		"revision": list["revision"], "action": "upsert", "target_host": testHostID,
		"rule": map[string]string{"id": ruleID, "yaml": definition},
	})
	require.Equal(t, float64(1), draft["impact"].(map[string]any)["user_decided_affected"])
	after := draft["target"].(map[string]any)["after"].(map[string]any)
	answer := after["identity"].(map[string]any)["hardware"].(map[string]any)
	require.Equal(t, "unidentified", answer["state"])
	require.Equal(t, "suggested", answer["shown"].(map[string]any)["state"])
	require.Empty(t, match())
	require.NotEmpty(t, draft["handle"])
	saved := invoke(confirmTool, map[string]any{"handle": draft["handle"]})
	cs = connect(t, catalogAPI(t, t.TempDir(), true), opts)
	require.Empty(t, match())
	cs = connect(t, catalogAPI(t, dir, true), opts)
	require.Equal(t, ruleID, match())
	product := invoke("get_catalog_product", map[string]any{"product_id": ruleID})
	require.Equal(t, "private", product["product"].(map[string]any)["source"])
	require.Empty(t, product["rules"])
	page := invoke("list_catalog_products", map[string]any{})
	require.Len(t, page["products"], 25)
	suspend := invoke(previewTool, map[string]any{"action": "disable-all", "revision": saved["revision"]})
	require.NotEmpty(t, suspend["handle"])
	require.Equal(t, ruleID, match())
	paused := invoke(confirmTool, map[string]any{"handle": suspend["handle"]})
	require.Empty(t, match())
	undo := invoke(previewTool, map[string]any{"action": "rollback", "revision": paused["revision"]})
	require.NotEmpty(t, undo["handle"])
	invoke(confirmTool, map[string]any{"handle": undo["handle"]})
	require.Equal(t, ruleID, match())
}

func TestPrivateCatalogServerOptIn(t *testing.T) {
	cs := connect(t, catalogAPI(t, t.TempDir(), false), Options{AllowCatalogWrites: true})
	res := call(t, cs, confirmTool, map[string]any{"handle": "unused"})
	require.True(t, res.IsError)
	require.Contains(t, text(t, res), "403")
}
