//go:build integration

package mcpserver

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// viewHost is a host as one view shows it: its display name with the source,
// and the stored hostname.
type viewHost struct{ name, source, hostname string }

// Views that build their rows without a full host row must name a host as the
// host list does (#1991).
func TestHostViews_ShowTheDisplayName(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, http.NoBody)
		req.Header.Set("X-API-Key", testKey)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}
	object := func(path string) map[string]any {
		t.Helper()
		var raw map[string]any
		require.NoError(t, json.NewDecoder(get(path).Body).Decode(&raw))
		return raw
	}

	group, device, scan := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO host_groups (id, name) VALUES ($1, 'views')`, group)
	exec(`INSERT INTO devices (id, name) VALUES ($1, 'views')`, device)
	exec(`INSERT INTO scan_jobs (id, status, started_at, completed_at) VALUES ($1, 'completed', NOW(), NOW())`, scan)
	runA, runB := uuid.New(), uuid.New()
	exec(`INSERT INTO discovery_jobs (id, network, method, status, created_at, started_at, completed_at) VALUES
		($1, '192.0.2.0/24', 'tcp', 'completed',
		 NOW() - INTERVAL '3 hours', NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours'),
		($2, '192.0.2.0/24', 'tcp', 'completed',
		 NOW() - INTERVAL '1 hour', NOW() - INTERVAL '1 hour', NOW() + INTERVAL '1 hour')`,
		runA, runB)

	zone := uuid.New()
	exec(`INSERT INTO dns_zones (id, name, zone_name, provider) VALUES ($1, 'views', 'example.test', 'axfr')`, zone)

	hosts := []struct {
		ip, hostname, custom, ptr string
		mdns, snmp, zone, cert    string
		want                      viewHost
	}{
		{ip: "192.0.2.10", hostname: "old.example.test", ptr: "new.example.test",
			want: viewHost{"new.example.test", "ptr", "old.example.test"}},
		{ip: "192.0.2.11", hostname: "stored.example.test", custom: "Front desk",
			want: viewHost{"Front desk", "custom", "stored.example.test"}},
		{ip: "192.0.2.12", want: viewHost{"192.0.2.12", "ip", ""}},
		{ip: "192.0.2.13", hostname: "stored-13.example.test", mdns: "speaker.local",
			want: viewHost{"speaker", "mdns", "stored-13.example.test"}},
		{ip: "192.0.2.14", hostname: "stored-14.example.test", snmp: "core-switch",
			want: viewHost{"core-switch", "snmp", "stored-14.example.test"}},
		{ip: "192.0.2.15", hostname: "stored-15.example.test", zone: "zone.example.test",
			want: viewHost{"zone.example.test", "dns_zone", "stored-15.example.test"}},
		{ip: "192.0.2.16", hostname: "stored-16.example.test", cert: "cert.example.test",
			want: viewHost{"cert.example.test", "cert", "stored-16.example.test"}},
	}
	want := map[string]viewHost{} // by address
	for _, h := range hosts {
		id := uuid.New()
		want[h.ip] = h.want
		exec(`INSERT INTO hosts
			(id, ip_address, status, hostname, custom_name, mdns_name, device_id, first_seen, last_seen)
			VALUES ($1, $2, 'up', NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), $6, NOW(), NOW())`,
			id, h.ip, h.hostname, h.custom, h.mdns, device)
		if h.ptr != "" {
			exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, h.ptr)
		}
		if h.snmp != "" {
			exec(`INSERT INTO host_snmp_data (host_id, sys_name) VALUES ($1, $2)`, id, h.snmp)
		}
		if h.zone != "" {
			exec(`INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip)
				VALUES ($1, $2, 'A', $3, $4::inet)`, zone, h.zone, h.ip, h.ip)
		}
		exec(`INSERT INTO host_timeout_events (host_id, discovery_run_id) VALUES ($1, $2)`, id, runB)
		exec(`INSERT INTO host_status_events (host_id, from_status, to_status) VALUES ($1, 'down', 'up')`, id)
		exec(`INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)`, id, group)
		exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name)
			VALUES ($1, $2, 443, 'tcp', 'open', 'https')`, scan, id)
		exec(`INSERT INTO certificates (host_id, port, not_after, dns_names)
			VALUES ($1, 443, NOW() + INTERVAL '5 days', array_remove(ARRAY[$2::text], ''))`, id, h.cert)
	}

	// rows reads the named list in a JSON object as hosts by address.
	rows := func(raw map[string]any, list, ipKey string) map[string]viewHost {
		t.Helper()
		out := map[string]viewHost{}
		items, ok := raw[list].([]any)
		require.True(t, ok, "%s is no list: %v", list, raw)
		for _, item := range items {
			row := item.(map[string]any)
			text := func(key string) string {
				s, _ := row[key].(string)
				return s
			}
			out[text(ipKey)] = viewHost{text("display_name"), text("display_name_source"), text("hostname")}
		}
		return out
	}

	for _, view := range []struct {
		name string
		rows func() map[string]viewHost
	}{
		{"host list", func() map[string]viewHost { return rows(object("/hosts"), "data", "ip_address") }},
		{"services", func() map[string]viewHost {
			return rows(object("/services/hosts?service=https"), "data", "ip_address")
		}},
		{"group members", func() map[string]viewHost {
			return rows(object("/groups/"+group.String()+"/hosts"), "data", "ip_address")
		}},
		{"device", func() map[string]viewHost {
			return rows(object("/devices/"+device.String()), "hosts", "ip_address")
		}},
		{"expiring certificates", func() map[string]viewHost {
			return rows(object("/certificates/expiring"), "certificates", "host_ip")
		}},
		{"JSON export", func() map[string]viewHost {
			var list []any
			require.NoError(t, json.NewDecoder(get("/hosts/export?format=json").Body).Decode(&list))
			return rows(map[string]any{"hosts": list}, "hosts", "ip")
		}},
		{"CSV export", func() map[string]viewHost {
			lines, err := csv.NewReader(get("/hosts/export?format=csv").Body).ReadAll()
			require.NoError(t, err)
			list := make([]any, 0, len(lines))
			for _, line := range lines[1:] {
				row := map[string]any{}
				for i, column := range lines[0] {
					row[column] = line[i]
				}
				list = append(list, row)
			}
			return rows(map[string]any{"hosts": list}, "hosts", "ip")
		}},
	} {
		t.Run(view.name, func(t *testing.T) { assert.Equal(t, want, view.rows()) })
	}

	diffs := map[string]string{
		"changes":    "/discovery/" + runB.String() + "/diff",
		"comparison": "/discovery/compare?run_a=" + runA.String() + "&run_b=" + runB.String(),
	}
	for _, list := range []string{"new_hosts", "gone_hosts", "changed_hosts"} {
		if list == "changed_hosts" {
			// Only a host known before the run can have changed.
			exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '1 day'`)
		}
		for name, path := range diffs {
			t.Run("discovery "+name+" "+list, func(t *testing.T) {
				assert.Equal(t, want, rows(object(path), list, "ip_address"))
			})
		}
	}

	t.Run("global search", func(t *testing.T) {
		labels := make([]string, 0, len(hosts))
		for _, hit := range object("/search?q=192.0.2")["results"].(map[string]any)["host"].([]any) {
			labels = append(labels, hit.(map[string]any)["label"].(string))
		}
		assert.ElementsMatch(t, []string{
			"192.0.2.10 (new.example.test)", "192.0.2.11 (Front desk)", "192.0.2.12",
			"192.0.2.13 (speaker)", "192.0.2.14 (core-switch)", "192.0.2.15 (zone.example.test)",
			"192.0.2.16 (cert.example.test)",
		}, labels, strings.Join(labels, "\n"))
	})

	t.Run("group member search finds the name shown", func(t *testing.T) {
		found := rows(object("/groups/"+group.String()+"/hosts?search=NEW.example"), "data", "ip_address")
		assert.Equal(t, map[string]viewHost{"192.0.2.10": want["192.0.2.10"]}, found)
	})
}

// The host list sorted by display name is in the order it shows, across pages
// and in exports, not in the order of the stored hostnames (#1991).
func TestHosts_SortByDisplayName(t *testing.T) {
	database, handler := liveAPI(t)
	ctx := context.Background()
	for _, h := range []struct{ ip, hostname, ptr string }{
		{"192.0.2.10", "zulu.example.test", "alpha.example.test"},
		{"192.0.2.11", "beta.example.test", ""},
		{"192.0.2.12", "", "Charlie.example.test"},
		{"192.0.2.13", "", ""},
		{"192.0.2.14", "aardvark.example.test", "delta.example.test"},
	} {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status, hostname) VALUES ($1, $2, 'up', NULLIF($3, ''))`,
			id, h.ip, h.hostname)
		require.NoError(t, err)
		if h.ptr != "" {
			_, err := database.ExecContext(ctx,
				`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, h.ptr)
			require.NoError(t, err)
		}
	}
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1"+path, http.NoBody)
		req.Header.Set("X-API-Key", testKey)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}

	names := []string{"alpha.example.test", "beta.example.test", "Charlie.example.test", "delta.example.test"}
	reversed := slices.Clone(names)
	slices.Reverse(reversed)
	for order, want := range map[string][]string{
		"asc":  append(slices.Clone(names), "192.0.2.13"),
		"desc": append(reversed, "192.0.2.13"), // a host without a name is last either way
	} {
		var paged []string
		for page := 1; page <= 3; page++ {
			var body struct {
				Data []struct {
					DisplayName string `json:"display_name"`
				} `json:"data"`
				Pagination struct {
					TotalItems int `json:"total_items"`
				} `json:"pagination"`
			}
			path := fmt.Sprintf("/hosts?sort_by=display_name&sort_order=%s&page_size=2&page=%d", order, page)
			require.NoError(t, json.NewDecoder(get(path).Body).Decode(&body))
			assert.Equal(t, len(want), body.Pagination.TotalItems)
			for _, h := range body.Data {
				paged = append(paged, h.DisplayName)
			}
		}
		assert.Equal(t, want, paged, "list, %s", order)

		var exported []struct {
			DisplayName string `json:"display_name"`
		}
		body := get("/hosts/export?format=json&sort_by=display_name&sort_order=" + order).Body
		require.NoError(t, json.NewDecoder(body).Decode(&exported))
		got := make([]string, 0, len(exported))
		for _, h := range exported {
			got = append(got, h.DisplayName)
		}
		assert.Equal(t, want, got, "export, %s", order)
	}
}
