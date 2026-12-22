package mcpserver

import (
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// Only the inventory is synthetic. Exercise the same REST, authentication,
// preview and filesystem boundaries a local MCP client uses.
type catalogInventory struct{}

func (catalogInventory) ListHostIDs(context.Context, *db.HostFilters, int) ([]uuid.UUID, error) {
	return []uuid.UUID{uuid.MustParse(testHostID)}, nil
}

func (catalogInventory) ListCertificates(context.Context, uuid.UUID) ([]*db.Certificate, error) {
	return nil, nil
}

func (catalogInventory) ListPortBanners(context.Context, uuid.UUID) ([]*db.PortBanner, error) {
	return nil, nil
}

func (catalogInventory) LoadDeviceTypeSignals(context.Context, uuid.UUID) (devicetype.Signals, string, error) {
	return devicetype.Signals{Hostnames: []string{"studio-player-one"}}, "manual", nil
}

func catalogAPI(t *testing.T, dir string, allowWrites bool) http.Handler {
	t.Helper()
	store, err := products.OpenStore(dir, "")
	require.NoError(t, err)
	svc := services.NewPrivateCatalogService(store, catalogInventory{}, catalogInventory{})
	get := func() (handlers.PrivateCatalogServicer, error) { return svc, nil }
	h := handlers.NewPrivateCatalogHandler(get, true, allowWrites)
	a := auth.NewAuthenticator(true, []string{testKey}, nil)
	r := mux.NewRouter()
	r.Use(middleware.AuthenticationWith(a, slog.Default()))
	r.HandleFunc(apiPrefix+"/auth/session", handlers.NewAuthSessionHandler(a, slog.Default()).GetSession)
	base := apiPrefix + catalogPath
	r.HandleFunc(base, h.List).Methods(http.MethodGet)
	r.HandleFunc(base+"/hosts/{id}", h.Lookup).Methods(http.MethodGet)
	r.HandleFunc(base+"/preview", h.Preview).Methods(http.MethodPost)
	r.HandleFunc(base+"/confirm", h.Confirm).Methods(http.MethodPost)
	return r
}

func TestPrivateRuleSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	opts := Options{AllowCatalogWrites: true}
	cs := connect(t, catalogAPI(t, dir, true), opts)
	invoke := func(name string, args map[string]any) map[string]any {
		t.Helper()
		return withNotice(t, call(t, cs, name, args))["user_supplied"].(map[string]any)
	}
	match := func() any {
		t.Helper()
		out := invoke("get_product_match", map[string]any{"host_id": testHostID})
		require.True(t, out["manual"].(bool))
		return out["match"].(map[string]any)["product_id"]
	}
	const ruleID = "local-studio-player"
	const definition = `schema_version: 1
kind: product
id: local-studio-player
manufacturer: Example
name: Studio player
provenance: Confirmed local naming convention
rules:
  - signal: hostname
    operator: prefix
    pattern: studio-player-
    strength: strong
`
	list := invoke("list_private_rules", map[string]any{})
	draft := invoke(previewTool, map[string]any{
		"revision": list["revision"], "action": "upsert", "target_host": testHostID,
		"rule": map[string]string{"id": ruleID, "yaml": definition},
	})
	require.Equal(t, float64(1), draft["impact"].(map[string]any)["manual_affected"])
	require.Empty(t, match())
	require.Contains(t, draft["handle"], "upsert:"+ruleID+":")
	saved := invoke(confirmTool, map[string]any{"handle": draft["handle"]})
	cs = connect(t, catalogAPI(t, t.TempDir(), true), opts)
	require.Empty(t, match())
	cs = connect(t, catalogAPI(t, dir, true), opts)
	require.Equal(t, ruleID, match())
	suspend := invoke(previewTool, map[string]any{"action": "disable-all", "revision": saved["revision"]})
	require.Contains(t, suspend["handle"], "disable-all:catalog:")
	require.Equal(t, ruleID, match())
	paused := invoke(confirmTool, map[string]any{"handle": suspend["handle"]})
	require.Empty(t, match())
	undo := invoke(previewTool, map[string]any{"action": "rollback", "revision": paused["revision"]})
	require.Contains(t, undo["handle"], "rollback:catalog:")
	invoke(confirmTool, map[string]any{"handle": undo["handle"]})
	require.Equal(t, ruleID, match())
}

func TestPrivateCatalogServerOptIn(t *testing.T) {
	cs := connect(t, catalogAPI(t, t.TempDir(), false), Options{AllowCatalogWrites: true})
	res := call(t, cs, confirmTool, map[string]any{"handle": "unused"})
	require.True(t, res.IsError)
	require.Contains(t, text(t, res), "403")
}
