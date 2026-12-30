//go:build integration

package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDeviceInventoryAcrossViews(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := t.Context()
	get := func(path string, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
		req.Header.Set("X-API-Key", testKey)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), out))
	}
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	const product = "ubiquiti-usw-flex"
	for i, ip := range []string{"192.0.2.1", "198.51.100.1", "203.0.113.1"} {
		_, err := database.ExecContext(ctx, `INSERT INTO hosts
 (id,ip_address,status,custom_name,device_type,device_type_source)
 VALUES($1,$2,'up',$3,'router','manual')`, ids[i], ip, []string{"First", "Second", "Last"}[i])
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `WITH d AS (INSERT INTO identity_decisions
 (id,host_id,action,kind,transport,port,virtual_host,
 product_id,label,family,version,edition,build,confirmed,reason,decided_at)
 VALUES($1,$2,'select','hardware','',0,'',$3,'','','','','',false,'',now())
 RETURNING host_id,id) INSERT INTO identity_live_decisions SELECT * FROM d`,
			uuid.New(), ids[i], []string{"devialet-dione", product, product}[i])
		require.NoError(t, err)
	}
	cs := connect(t, handler, Options{AllowWrites: true})
	decode(t, call(t, cs, "join_hosts", map[string]any{"host_ids": ids}))
	var results struct {
		Results map[string][]struct{ ID string }
	}
	get("/search?q=198.51.100.1", &results)
	require.Len(t, results.Results["host"], 1)
	require.Equal(t, ids[1], results.Results["host"][0].ID)
	var counts map[string]int
	get("/catalog/product-counts", &counts)
	require.Equal(t, 1, counts[product])
	for _, filter := range []string{
		"network=198.51.100.0/24", "product=" + product, "search=192.0.2.1", "sort_by=display_name"} {
		var page struct {
			Data       []map[string]any
			Pagination map[string]int
		}
		get("/hosts?"+filter, &page)
		require.Len(t, page.Data, 1)
		require.Equal(t, 1, page.Pagination["total_items"])
		require.Equal(t, 3, page.Pagination["total_addresses"])
		require.Equal(t, "Last", page.Data[0]["display_name"])
		require.Len(t, page.Data[0]["addresses"], 3)
		var exported []map[string]any
		get("/hosts/export?format=json&"+filter, &exported)
		require.Len(t, exported, 3)
		names := make([]any, 0, len(exported))
		for _, row := range exported {
			names = append(names, row["display_name"])
			require.Equal(t, "Last", row["device_name"])
			require.Equal(t, page.Data[0]["id"], row["device_id"])
			require.Len(t, row["addresses"], 3)
		}
		require.ElementsMatch(t, []any{"First", "Second", "Last"}, names)
	}
	var coverage map[string]any
	get("/hosts/coverage?status=up", &coverage)
	require.EqualValues(t, 1, coverage["total"])
	for _, id := range ids {
		var detail map[string]any
		get("/hosts/"+id, &detail)
		require.Equal(t, id, detail["id"])
		hardware := detail["identity"].(map[string]any)["hardware"].(map[string]any)
		require.Equal(t, product, hardware["product_id"])
		require.Len(t, detail["addresses"], 3)
	}
	listed := withNotice(t, call(t, cs, "list_hosts", map[string]any{"search": "203.0.113.1"}))
	hosts := listed["hosts"].([]any)
	require.Len(t, hosts, 1)
	require.Len(t, hosts[0].(map[string]any)["addresses"], 3)
	require.EqualValues(t, 1, listed["pagination"].(map[string]any)["total_items"])
	decode(t, call(t, cs, "separate_host", map[string]any{"host_id": ids[0], "all": true}))
	require.Len(t, withNotice(t, call(t, cs, "list_hosts", map[string]any{}))["hosts"], 3)
}
