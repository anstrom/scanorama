package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const modelTableRequest = `{
	"id":"local-aster",
	"model_table":{
		"vendor":"Aster Works","family":"Aster readers","input":"network_name",
		"adapter_brand":"Aster Works","pattern":"^aster-(?P<code>[a-z0-9]+)$",
		"rows":[{"code":"r1","model":"Aster R1"},{"code":"r2","model":"Aster R2"}]
	}
}`

func TestLocalModelTableAPI(t *testing.T) {
	for _, allow := range []bool{true, false} {
		srv, _, mock := catalogRouteServer(t, true, allow)
		request := func(path, method string, body map[string]any) *httptest.ResponseRecorder {
			t.Helper()
			return catalogRouteRequest(t, srv, method, localPath+path, configCatalogKey, body)
		}
		list := routeObject(t, request("", http.MethodGet, nil))
		payload := map[string]any{"revision": list["revision"], "action": "upsert"}
		var rule map[string]any
		require.NoError(t, json.Unmarshal([]byte(modelTableRequest), &rule))
		payload["rule"] = rule
		table := rule["model_table"].(map[string]any)
		rows := table["rows"].([]any)
		rows[1].(map[string]any)["code"] = "R1"
		rec := request("/preview", http.MethodPost, payload)
		require.Equal(t, 400, rec.Code, rec.Body.String())
		var invalid map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &invalid))
		assert.Equal(t, map[string]any{
			"row": float64(2), "field": "code", "message": "code already appears in this table",
		}, invalid["rule_error"])
		rows[1].(map[string]any)["code"] = 123
		rec = request("/preview", http.MethodPost, payload)
		require.Equal(t, 400, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &invalid))
		assert.Equal(t, map[string]any{
			"row": float64(2), "field": "rows", "message": "enter an object with code and model text",
		}, invalid["rule_error"])
		rows[1].(map[string]any)["code"] = "R2,1"
		table["pattern"] = "^aster-(?P<code>[a-z0-9,]+)$"
		table["input"] = "mdns.device"
		inventory := func() {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id FROM hosts WHERE id >").WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectRollback()
		}
		inventory()
		proposal := routeObject(t, request("/preview", http.MethodPost, payload))
		assert.Equal(t, rule, proposal["changes"].([]any)[0].(map[string]any)["after"])
		confirm := map[string]any{"handle": proposal["handle"]}
		if allow {
			inventory()
		}
		rec = request("/confirm", http.MethodPost, confirm)
		if !allow {
			assert.Equal(t, 403, rec.Code)
		} else {
			result := routeObject(t, rec)
			assert.NotEqual(t, list["revision"], result["revision"])
			assert.Equal(t, 409, request("/preview", http.MethodPost, payload).Code)
			list = routeObject(t, request("", http.MethodGet, nil))
			assert.Equal(t, rule, list["rules"].([]any)[0])
			assert.Equal(t, 409, request("/confirm", http.MethodPost, confirm).Code)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
