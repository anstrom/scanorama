//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Scan results name the host stored on each row by the same rules as the host
// list, also after another host has taken its address.
func TestScanResults_NameTheStoredHost(t *testing.T) {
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
	job := uuid.New()
	exec(`INSERT INTO scan_jobs (id, status, created_at, started_at, completed_at)
		VALUES ($1, 'completed', NOW(), NOW(), NOW())`, job)
	addHost := func(ip string, port int) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')`, id, ip)
		if port > 0 {
			exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, scanned_at)
				VALUES ($1, $2, $3, 'tcp', 'open', NOW())`, job, id, port)
		}
		return id
	}
	addPTR := func(id uuid.UUID, name string) {
		exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, name)
	}

	ranked := addHost("192.0.2.10", 22)
	exec(`UPDATE hosts SET mdns_name = 'mdns.local' WHERE id = $1`, ranked)
	addPTR(ranked, "ptr.example.test")
	custom := addHost("192.0.2.11", 23)
	exec(`UPDATE hosts SET custom_name = 'Front desk' WHERE id = $1`, custom)
	addPTR(custom, "desk.example.test")
	manual := addHost("192.0.2.12", 24)
	exec(`UPDATE hosts SET hostname = 'typed.example.test', hostname_source = 'manual' WHERE id = $1`, manual)
	addPTR(manual, "auto.example.test")
	addHost("192.0.2.13", 25)

	// The first host moves on and a new one takes its address.
	exec(`UPDATE hosts SET ip_address = '192.0.2.50' WHERE id = $1`, ranked)
	newcomer := addHost("192.0.2.10", 0)
	exec(`UPDATE hosts SET custom_name = 'Newcomer' WHERE id = $1`, newcomer)

	serve := func(method, path, body string) []byte {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		srv.GetRouter().ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
		return w.Body.Bytes()
	}
	// names maps each port to hostname, display name and its source.
	names := func() map[float64][3]any {
		var resp struct {
			Results []map[string]any `json:"results"`
		}
		require.NoError(t, json.Unmarshal(serve(http.MethodGet, "/scans/"+job.String()+"/results", ""), &resp))
		out := make(map[float64][3]any)
		for _, row := range resp.Results {
			port, ok := row["port"].(float64)
			require.True(t, ok)
			out[port] = [3]any{row["hostname"], row["display_name"], row["display_name_source"]}
		}
		return out
	}
	want := map[float64][3]any{
		22: {"mdns", "mdns", "mdns"},
		23: {"Front desk", "Front desk", "custom"},
		24: {"typed.example.test", "typed.example.test", "manual"},
		25: {nil, "192.0.2.13", "ip"},
	}
	assert.Equal(t, want, names())

	// A saved rank order renames on the next request; overrides stay.
	serve(http.MethodPut, "/admin/settings",
		`{"key":"identity.rank_order","value":"[\"ptr\",\"mdns\"]"}`)
	want[22] = [3]any{"ptr.example.test", "ptr.example.test", "ptr"}
	assert.Equal(t, want, names())
}
