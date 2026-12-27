//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostProductModelRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	// Authenticated catalog routes require a private catalog work directory.
	cfg := createTestConfig()
	cfg.Daemon.WorkDir = t.TempDir()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{identityTestKey}
	database := newScratchDatabase(t)
	srv, err := New(cfg, database)
	require.NoError(t, err)
	a := identityAPI{database: database, srv: srv}
	host := a.addHost(t, "192.0.2.21")
	a.addPort(t, host, "open", "GitLab", "17.8.2", time.Now().Add(-time.Hour))
	path := "/hosts/" + host.String()
	request := func(method, url string, body any) map[string]any {
		t.Helper()
		w := a.serve(method, url, identityTestKey, body)
		require.Equal(t, http.StatusOK, w.Code, "%s %s: %s", method, url, w.Body.String())
		var result map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&result))
		return result
	}

	const suggested = "Phantom I 108 dB"
	var models []any
	for _, item := range request(http.MethodGet, "/products", nil)["products"].([]any) {
		product := item.(map[string]any)
		if product["id"] == "devialet" {
			models = product["models"].([]any)
		}
	}
	require.Contains(t, models, suggested)
	automatic := request(http.MethodGet, path+"/products", nil)
	assert.NotContains(t, automatic, "user_product")

	const reason = "From the speaker label"
	for _, model := range []string{suggested, "Unlisted speaker", ""} {
		saved := request(http.MethodPut, path+"/product", map[string]string{
			"status": "confirmed", "product_id": "devialet", "model": model, "reason": reason,
		})
		matches := request(http.MethodGet, path+"/products", nil)
		assert.Equal(t, saved, matches["user_product"])
		assert.Equal(t, "confirmed", saved["status"])
		assert.Equal(t, reason, saved["reason"])
		delete(matches, "user_product")
		assert.Equal(t, automatic, matches)

		device := map[string]any{
			"kind": "device", "product_id": "devialet", "name": "Devialet", "manufacturer": "Devialet",
		}
		if model == "" {
			assert.NotContains(t, saved, "model")
		} else {
			assert.Equal(t, model, saved["model"])
			device["model"] = model
		}
		want := []any{device, map[string]any{
			"kind": "software", "product_id": "gitlab", "name": "GitLab", "manufacturer": "GitLab",
		}}
		assert.Equal(t, want, request(http.MethodGet, path, nil)["products"])
		if model == suggested {
			changed := request(http.MethodPut, path, map[string]string{"hostname": "living-room"})
			assert.Equal(t, want, changed["products"])
		}
		rows := request(http.MethodGet, "/hosts", nil)["data"].([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].(map[string]any)["products"])
	}
}
