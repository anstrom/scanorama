package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	confirmTool  = "confirm_private_rule"
	previewTool  = "preview_private_rule"
	confirmRoute = "POST /api/v1/private-catalog/confirm"
)

func TestPrivateCatalogToolPermissions(t *testing.T) {
	for _, opts := range []Options{{}, {AllowWrites: true, AllowScans: true}, {AllowCatalogWrites: true}} {
		cs := connect(t, newFakeAPI(t), opts)
		res, err := cs.ListTools(context.Background(), nil)
		require.NoError(t, err)
		var found bool
		for _, tool := range res.Tools {
			if tool.Name != confirmTool {
				continue
			}
			found = true
			assert.False(t, tool.Annotations.ReadOnlyHint)
			assert.False(t, tool.Annotations.IdempotentHint)
			require.NotNil(t, tool.Annotations.DestructiveHint)
			assert.True(t, *tool.Annotations.DestructiveHint)
		}
		assert.Equal(t, opts.AllowCatalogWrites, found)
	}
}

func TestPrivateCatalogWorkflow(t *testing.T) {
	api := newFakeAPI(t)
	const yaml = "schema_version: 1\nnotes: |\n  " + injection + "\n"
	api.json("GET /api/v1/private-catalog", func() any { return map[string]any{"revision": "one", "rules": []any{}} })
	api.json("GET /api/v1/private-catalog/hosts/"+testHostID, func() any {
		return map[string]any{"match": map[string]any{"product_id": "local-demo"}}
	})
	api.json("POST /api/v1/private-catalog/preview", func() any {
		return map[string]any{"handle": "ticket", "changes": []any{map[string]string{"yaml": yaml}}}
	})
	api.json(confirmRoute, func() any { return map[string]any{"revision": "two"} })
	cs := connect(t, api, Options{AllowCatalogWrites: true})
	invoke := func(name string, args map[string]any) map[string]any {
		t.Helper()
		return withNotice(t, call(t, cs, name, args))["user_supplied"].(map[string]any)
	}
	assert.Equal(t, "one", invoke("list_private_rules", map[string]any{})["revision"])
	lookup := invoke("get_product_match", map[string]any{"host_id": testHostID})
	assert.Equal(t, "local-demo", lookup["match"].(map[string]any)["product_id"])
	draft := map[string]any{"action": "upsert", "revision": "one", "target_host": testHostID,
		"rule": map[string]any{"id": "local-demo", "yaml": yaml}}
	preview := invoke(previewTool, draft)
	assert.Equal(t, yaml, preview["changes"].([]any)[0].(map[string]any)["yaml"])
	require.Len(t, api.writes(), 1)
	assert.Equal(t, "/api/v1/private-catalog/preview", api.writes()[0].Path)
	encoded, err := json.Marshal(draft)
	require.NoError(t, err)
	assert.JSONEq(t, string(encoded), api.writes()[0].Body)
	saved := invoke(confirmTool, map[string]any{"handle": preview["handle"]})
	assert.Equal(t, "two", saved["revision"])
	require.Len(t, api.writes(), 2)
	assert.JSONEq(t, `{"handle":"ticket"}`, api.writes()[1].Body)
}

func TestPrivateCatalogFailures(t *testing.T) {
	api := newFakeAPI(t)
	api.authEnabled = false
	cs := connect(t, api, Options{AllowCatalogWrites: true})
	assert.True(t, call(t, cs, confirmTool, map[string]any{"handle": "test"}).IsError)
	assert.True(t, call(t, cs, confirmTool, map[string]any{"handle": " "}).IsError)
	assert.True(t, call(t, cs, "get_product_match", map[string]any{"host_id": "invalid"}).IsError)
	assert.True(t, call(t, cs, previewTool, map[string]any{
		"revision": "one", "action": "rollback", "target_host": "invalid",
	}).IsError)
	assert.Empty(t, api.writes())
	stale := newFakeAPI(t)
	stale.status(confirmRoute, http.StatusConflict, "stale revision")
	staleClient := connect(t, stale, Options{AllowCatalogWrites: true})
	res := call(t, staleClient, confirmTool, map[string]any{"handle": "expired"})
	require.True(t, res.IsError)
	assert.Contains(t, text(t, res), "stale revision")
}
