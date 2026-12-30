//go:build integration

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// newScratchDatabase returns a migrated database of its own: other packages
// test against the shared one at the same time and write its settings.
func newScratchDatabase(t *testing.T) *db.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, cfg, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	name := fmt.Sprintf("scanorama_rank_test_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name)
		assert.NoError(t, err)
		_ = admin.Close()
	})
	database, err := db.ConnectAndMigrate(ctx, &db.Config{
		Host: cfg.Host, Port: cfg.Port, Database: name, Username: cfg.Username, Password: cfg.Password,
		SSLMode: cfg.SSLMode, MaxOpenConns: 5, MaxIdleConns: 2,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// Saving identity.rank_order through the API renames the hosts in every view on
// the next request, without a restart.
func TestSavedRankOrder_AppliesToEveryEndpoint(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database := newScratchDatabase(t)
	srv, err := New(createTestConfig(), database)
	require.NoError(t, err)

	exec := func(query string, args ...any) {
		_, err := database.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}
	addHost := func(ip, name string) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO hosts (id, ip_address, status, mdns_name) VALUES ($1, $2::inet, 'up', $3)`,
			id, ip, "mdns-"+name+".local")
		exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`,
			id, "ptr-"+name+".example.test")
		return id
	}
	// Sorting by name lists a first with mDNS names and b first with PTR names.
	a, b := addHost("192.0.2.10", "a"), addHost("192.0.2.11", "b")
	exec(`UPDATE host_dns_records SET value = 'ptr-z.example.test' WHERE host_id = $1`, a)
	named := addHost("192.0.2.12", "c")
	exec(`UPDATE hosts SET custom_name = 'Front desk' WHERE id = $1`, named)
	group := uuid.New()
	exec(`INSERT INTO host_groups (id, name) VALUES ($1, 'rank')`, group)
	exec(`INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)`, a, group)
	exec(`INSERT INTO certificates (host_id, port, subject_cn, not_after)
		VALUES ($1, 443, 'unverified.example.test', NOW() + INTERVAL '1 day')`, a)
	exec(`INSERT INTO networks (name, cidr, is_active) VALUES ('rank', '192.0.2.0/24', true)`)

	serve := func(method, path, body string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		srv.GetRouter().ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
		return w.Body.String()
	}

	views := []string{
		"/hosts/export?format=csv", "/hosts/export?format=json", "/hosts/changes",
		"/networks/address-map", "/search?q=192.0.2.10", "/groups/" + group.String() + "/hosts",
		"/certificates/expiring?days=30",
	}
	check := func(shown, hidden string, first uuid.UUID) {
		t.Helper()
		for _, path := range views {
			body := serve(http.MethodGet, path, "")
			assert.Contains(t, body, shown, path)
			assert.NotContains(t, body, hidden, path)
		}
		for _, path := range []string{"/hosts", "/hosts/export?format=csv", "/networks/address-map"} {
			assert.Contains(t, serve(http.MethodGet, path, ""), "Front desk", "a custom name always wins")
		}

		var detail struct {
			DisplayName string `json:"display_name"`
			Candidates  []struct {
				Name string `json:"name"`
			} `json:"name_candidates"`
		}
		require.NoError(t, json.Unmarshal([]byte(serve(http.MethodGet, "/hosts/"+a.String(), "")), &detail))
		assert.Contains(t, detail.DisplayName, shown)
		require.NotEmpty(t, detail.Candidates)
		assert.Equal(t, detail.DisplayName, detail.Candidates[0].Name)

		// "Front desk" sorts before both kinds of name.
		var page struct {
			Data []struct {
				ID          uuid.UUID `json:"id"`
				DisplayName string    `json:"display_name"`
				OtherNames  []struct {
					Name string `json:"name"`
				} `json:"other_names"`
			} `json:"data"`
		}
		sorted := serve(http.MethodGet, "/hosts?sort_by=display_name&sort_order=asc", "")
		require.NoError(t, json.Unmarshal([]byte(sorted), &page))
		require.Len(t, page.Data, 3)
		assert.Equal(t, named, page.Data[0].ID)
		assert.Equal(t, first, page.Data[1].ID)
		for _, row := range page.Data[1:] {
			assert.Contains(t, row.DisplayName, shown)
			assert.NotContains(t, row.DisplayName, hidden)
			require.Len(t, row.OtherNames, 1)
			assert.Contains(t, row.OtherNames[0].Name, hidden)
		}
	}

	save := func(order string) {
		body, err := json.Marshal(map[string]string{"key": "identity.rank_order", "value": order})
		require.NoError(t, err)
		serve(http.MethodPut, "/admin/settings", string(body))
	}

	check("mdns-", "ptr-", a)
	save(`["ptr","mdns","cert","snmp","dns_zone"]`)
	check("ptr-", "mdns-", b)
	save(`["mdns","ptr"]`)
	check("mdns-", "ptr-", a)

	exec(`DELETE FROM settings WHERE key = 'identity.rank_order'`)
	check("mdns-", "ptr-", a)
}
