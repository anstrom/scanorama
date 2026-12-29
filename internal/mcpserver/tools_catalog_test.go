package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalRulesPageKeepsYAMLAndOmitsBundledProducts(t *testing.T) {
	api := newFakeAPI(t)
	const yaml = "target: apple-iphone-6\n# " + injection + "\n"
	rules := make([]map[string]any, 0)
	products := []map[string]any{{"source": "bundled", "product": map[string]any{"id": "bundled-only"}}}
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("local-%d", i)
		rules = append(rules, map[string]any{"id": id, "yaml": yaml})
		products = append(products, map[string]any{"source": "private", "product": map[string]any{"id": id}})
	}
	api.json("GET /api/v1/local-rules", func() any {
		return map[string]any{"revision": "one", "can_save": true, "can_rollback": true,
			"rules": rules, "products": products, "diagnostics": []any{map[string]string{"message": "check"}}}
	})
	cs := connect(t, api, Options{})
	read := func(args map[string]any) map[string]any {
		t.Helper()
		res := call(t, cs, "list_local_rules", args)
		require.NotContains(t, text(t, res), "bundled-only")
		page := withNotice(t, res)["user_supplied"].(map[string]any)
		require.Equal(t, "one", page["revision"])
		require.Equal(t, true, page["can_save"])
		require.Equal(t, true, page["can_rollback"])
		require.Len(t, page["diagnostics"], 1)
		require.EqualValues(t, 2, page["total_pages"])
		require.EqualValues(t, 1, page["bundled_products_omitted"])
		return page
	}
	first := read(nil)
	require.EqualValues(t, 1, first["page"])
	require.Len(t, first["rules"], 5)
	require.Len(t, first["products"], 5)
	require.EqualValues(t, 1, first["rules_omitted"])
	require.EqualValues(t, 1, first["local_products_omitted"])
	last := read(map[string]any{"page": 2})
	require.EqualValues(t, 2, last["page"])
	require.EqualValues(t, 5, last["rules_omitted"])
	require.Equal(t, []any{rules[5]}, last["rules"])
	require.Len(t, last["products"], 1)
	empty := read(map[string]any{"page": 3})
	require.Equal(t, []any{}, empty["rules"])
	require.Equal(t, []any{}, empty["products"])
}

const (
	confirmTool  = "confirm_local_rule"
	previewTool  = "preview_local_rule"
	confirmRoute = "POST /api/v1/local-rules/confirm"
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
	const yaml = "target: apple-iphone-6\n# " + injection + "\n"
	api.json("GET /api/v1/local-rules", func() any { return map[string]any{"revision": "one", "rules": []any{}} })
	api.json("GET /api/v1/local-rules/hosts/"+testHostID, func() any {
		return map[string]any{"matches": []any{map[string]any{"product_id": "local-demo"}}}
	})
	api.json("POST /api/v1/local-rules/preview", func() any {
		return map[string]any{"handle": "ticket", "changes": []any{map[string]string{"yaml": yaml}}}
	})
	api.json(confirmRoute, func() any { return map[string]any{"revision": "two"} })
	cs := connect(t, api, Options{AllowCatalogWrites: true})
	invoke := func(name string, args map[string]any) map[string]any {
		t.Helper()
		return withNotice(t, call(t, cs, name, args))["user_supplied"].(map[string]any)
	}
	assert.Equal(t, "one", invoke("list_local_rules", map[string]any{})["revision"])
	lookup := invoke("lookup_local_rules", map[string]any{"host_id": testHostID})
	assert.Equal(t, "local-demo", lookup["matches"].([]any)[0].(map[string]any)["product_id"])
	draft := map[string]any{"action": "upsert", "revision": "one", "target_host": testHostID,
		"rule": map[string]any{"id": "local-demo", "yaml": yaml}}
	preview := invoke(previewTool, draft)
	assert.Equal(t, yaml, preview["changes"].([]any)[0].(map[string]any)["yaml"])
	require.Len(t, api.writes(), 1)
	assert.Equal(t, "/api/v1/local-rules/preview", api.writes()[0].Path)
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
	assert.True(t, call(t, cs, "lookup_local_rules", map[string]any{"host_id": "invalid"}).IsError)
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
