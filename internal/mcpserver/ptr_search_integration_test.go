//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A PTR record is searched as it is shown: trimmed, and not at all when blank.
// The bulk changes select hosts by the same search, so it must not match a
// host by whitespace nobody sees.
func TestPTRSearch_WhitespaceSelectsNoHosts(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	for ip, ptr := range map[string]string{
		"192.0.2.10": "   ",
		"192.0.2.11": "\t\u00a0",
		"192.0.2.12": "  pad.example.com  ",
	} {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')`, id, ip)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx,
			`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, ptr)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		search string
		want   int
	}{
		{" ", 0}, {"\t", 0}, {"\u00a0", 0}, {" pad", 0}, {"example.com ", 0}, {"pad.example.com", 1},
	} {
		listed, ok := searchRequest(t, handler, http.MethodGet, "/hosts", tc.search, "")["data"].([]any)
		require.True(t, ok)
		assert.Len(t, listed, tc.want, "list %q", tc.search)
		for path, change := range map[string]string{
			"/hosts/bulk/device-type": `"device_type":"nas"`,
			"/hosts/bulk/os":          `"family":"Embedded"`,
		} {
			done := searchRequest(t, handler, http.MethodPost, path, tc.search, `{"all_matching":true,`+change+`}`)
			assert.EqualValues(t, tc.want, done["updated"], "%s %q", path, tc.search)
		}
	}

	var changed []string
	require.NoError(t, database.SelectContext(ctx, &changed,
		`SELECT host(ip_address) FROM hosts WHERE device_type_source = 'manual' OR os_family = 'Embedded'`))
	assert.Equal(t, []string{"192.0.2.12"}, changed)
}

// The list, its count and a bulk change on all matching hosts agree on every
// name a host can be shown under.
func TestNameSearch_ListAndAllMatchingAgree(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	named, other := uuid.New(), uuid.New()
	exec(`INSERT INTO hosts (id, ip_address, status, custom_name, hostname, mdns_name) VALUES
		($1, '192.0.2.20', 'up', 'Front desk', 'stored.example.test', 'hall-printer.local'),
		($2, '192.0.2.21', 'up', NULL, NULL, NULL)`, named, other)
	exec(`INSERT INTO host_snmp_data (host_id, sys_name) VALUES ($1, 'core-switch')`, named)
	exec(`INSERT INTO certificates (host_id, port, sans, dns_names) VALUES
		($1, 443, '{verified.example.test,elsewhere.example.test}', '{verified.example.test}'),
		($2, 443, '{elsewhere.example.test}', '{}')`, named, other)

	for search, want := range map[string]int{
		"front desk": 1, "stored.example": 1, "hall-printer": 1, "core-switch": 1, "verified.example": 1,
		"elsewhere": 0, ".local": 0, "/32": 0,
	} {
		listed := searchRequest(t, handler, http.MethodGet, "/hosts", search, "")
		rows, ok := listed["data"].([]any)
		require.True(t, ok)
		assert.Len(t, rows, want, "list %q", search)
		pagination, ok := listed["pagination"].(map[string]any)
		require.True(t, ok)
		assert.EqualValues(t, want, pagination["total_items"], "count %q", search)
		done := searchRequest(t, handler, http.MethodPost, "/hosts/bulk/device-type", search,
			`{"all_matching":true,"device_type":"nas"}`)
		assert.EqualValues(t, want, done["updated"], "bulk %q", search)
	}

	var changed []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &changed,
		`SELECT id FROM hosts WHERE device_type_source = 'manual'`))
	assert.Equal(t, []uuid.UUID{named}, changed)
}

// searchRequest sends an API request with a search parameter and returns the
// decoded response.
func searchRequest(t *testing.T, handler http.Handler, method, path, search, body string) map[string]any {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/v1"+path+"?"+url.Values{"search": {search}}.Encode(), reader)
	req.Header.Set("X-API-Key", testKey)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}
