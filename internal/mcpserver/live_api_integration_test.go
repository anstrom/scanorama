//go:build integration

package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// liveAPI is a scanorama API server on a database of its own, so a test can
// count every row in it. The database is dropped when the test ends.
func liveAPI(t *testing.T) (*db.DB, http.Handler) {
	t.Helper()
	ctx := context.Background()
	server, err := helpers.GetAvailableDatabase()
	if err != nil {
		t.Skipf("skipping: %v", err)
	}
	dbCfg := db.Config{
		Host: server.Host, Port: server.Port, Database: server.Database, Username: server.Username,
		Password: server.Password, SSLMode: server.SSLMode, MaxOpenConns: 2, MaxIdleConns: 2,
		ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Minute,
	}
	admin, err := db.Connect(ctx, &dbCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	dbCfg.Database = fmt.Sprintf("scanorama_test_mcp_%d", time.Now().UnixNano())
	name := dbCfg.Database
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name))
	require.NoError(t, err)
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, name, t.Logf) })
	database, err := db.ConnectAndMigrate(ctx, &dbCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	cfg := config.Default()
	cfg.Database = dbCfg
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{testKey}
	cfg.API.RateLimitEnabled = false
	srv, err := api.New(cfg, database)
	require.NoError(t, err)
	return database, srv.GetRouter()
}

func TestAddTags_RemovedByTheTextShown(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, id, "192.0.2.11")
	require.NoError(t, err)
	storedTags := func() pq.StringArray {
		var stored pq.StringArray
		require.NoError(t, database.QueryRowContext(ctx, `SELECT tags FROM hosts WHERE id = $1`, id).Scan(&stored))
		return stored
	}

	cs := connect(t, handler, Options{AllowWrites: true})
	const tag, shown = "می\u200cروم", "میروم"
	withNotice(t, call(t, cs, "add_tags", map[string]any{"host_id": id.String(), "tags": []any{tag}}))
	require.Equal(t, pq.StringArray{tag}, storedTags())

	out := withNotice(t, call(t, cs, "remove_tags", map[string]any{"host_id": id.String(), "tags": []any{shown}}))
	lists, ok := out["user_supplied"].(map[string]any)
	require.True(t, ok, "the result lists what was removed")
	assert.Equal(t, []any{removedTag(shown, 1)}, lists["removed"])
	assert.Empty(t, storedTags())
}

func TestRemoveTags_StoredSpellings(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, tags) VALUES ($1, $2, $3)`,
		id, "192.0.2.10", pq.Array([]string{"living  room", "media\u200dcenter", "keep"}))
	require.NoError(t, err)

	cs := connect(t, handler, Options{AllowWrites: true})
	out := withNotice(t, call(t, cs, "remove_tags", map[string]any{
		"host_id": id.String(), "tags": []any{"living room", "mediacenter", "attic"},
	}))
	lists, ok := out["user_supplied"].(map[string]any)
	require.True(t, ok, "the result lists what was removed")
	assert.Equal(t, []any{removedTag("living room", 1), removedTag("mediacenter", 1)}, lists["removed"])
	assert.Equal(t, []any{"attic"}, lists["not_found"])

	var stored pq.StringArray
	require.NoError(t, database.QueryRowContext(ctx, `SELECT tags FROM hosts WHERE id = $1`, id).Scan(&stored))
	assert.Equal(t, pq.StringArray{"keep"}, stored)
}

// Tags differ by more than their case, for assistants as for the web UI.
func TestTags_CaseIgnored(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, tags) VALUES ($1, $2, $3)`,
		id, "192.0.2.12", pq.Array([]string{"keep"}))
	require.NoError(t, err)
	storedTags := func() pq.StringArray {
		var stored pq.StringArray
		require.NoError(t, database.QueryRowContext(ctx, `SELECT tags FROM hosts WHERE id = $1`, id).Scan(&stored))
		return stored
	}

	cs := connect(t, handler, Options{AllowWrites: true})
	withNotice(t, call(t, cs, "add_tags", map[string]any{
		"host_id": id.String(), "tags": []any{"Media", "MEDIA", "Keep"},
	}))
	assert.ElementsMatch(t, []string{"keep", "media"}, storedTags())

	out := withNotice(t, call(t, cs, "remove_tags", map[string]any{"host_id": id.String(), "tags": []any{"Media"}}))
	lists, ok := out["user_supplied"].(map[string]any)
	require.True(t, ok, "the result lists what was removed")
	assert.Equal(t, []any{removedTag("media", 1)}, lists["removed"])
	assert.Equal(t, pq.StringArray{"keep"}, storedTags())
}

func TestNetworkSummary_DisabledNetworks(t *testing.T) {
	database, handler := liveAPI(t)
	_, err := database.ExecContext(context.Background(), `INSERT INTO networks
		(name, cidr, discovery_method, is_active)
		VALUES ('enabled', '192.0.2.0/24', 'tcp', true), ('disabled', '198.51.100.0/24', 'tcp', false)`)
	require.NoError(t, err)

	cs := connect(t, handler, Options{})
	out := withNotice(t, call(t, cs, "get_network_summary", nil))
	active := map[string]any{}
	for _, n := range out["networks"].([]any) {
		row := n.(map[string]any)
		active[row["cidr"].(string)] = row["is_active"]
	}
	assert.Equal(t, map[string]any{"192.0.2.0/24": true, "198.51.100.0/24": false}, active)
	assert.EqualValues(t, 2, out["total_networks"])
}

// distribution maps each bucket of a summary's distribution to its count.
func distribution(rows any, key string) map[string]float64 {
	out := map[string]float64{}
	for _, r := range rows.([]any) {
		row := r.(map[string]any)
		out[row[key].(string)] += row["count"].(float64)
	}
	return out
}

func TestNetworkSummary_OSCountsAgree(t *testing.T) {
	database, handler := liveAPI(t)
	// Eleven families, the i-th with i hosts, and three hosts without one.
	families := []any{nil, nil, ""}
	want := map[string]float64{db.OSFamilyUnknown: 3}
	for i := 1; i <= 11; i++ {
		family := fmt.Sprintf("family-%02d", i)
		want[family] = float64(i)
		for range i {
			families = append(families, family)
		}
	}
	for i, family := range families {
		_, err := database.ExecContext(context.Background(),
			`INSERT INTO hosts (ip_address, os_family) VALUES ($1, $2)`, fmt.Sprintf("192.0.2.%d", i+1), family)
		require.NoError(t, err)
	}

	cs := connect(t, handler, Options{})
	whole := withNotice(t, call(t, cs, "get_network_summary", nil))
	one := decode(t, call(t, cs, "get_network_summary", map[string]any{"network": "192.0.2.0/24"}))
	assert.EqualValues(t, len(families), one["total_hosts"])
	assert.Equal(t, want, distribution(whole["hosts_by_os_family"], "family"))
	assert.Equal(t, want, distribution(one["by_os_family"], "value"))
}
