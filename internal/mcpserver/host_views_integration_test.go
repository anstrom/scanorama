//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		($1, '192.0.2.0/24', 'tcp', 'completed', NOW() - INTERVAL '3 hours', NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours'),
		($2, '192.0.2.0/24', 'tcp', 'completed', NOW() - INTERVAL '1 hour', NOW() - INTERVAL '1 hour', NOW() + INTERVAL '1 hour')`,
		runA, runB)

	hosts := []struct {
		ip, hostname, custom, ptr string
		want                      viewHost
	}{
		{ip: "192.0.2.10", hostname: "old.example.test", ptr: "new.example.test",
			want: viewHost{"new.example.test", "ptr", "old.example.test"}},
		{ip: "192.0.2.11", hostname: "stored.example.test", custom: "Front desk",
			want: viewHost{"Front desk", "custom", "stored.example.test"}},
		{ip: "192.0.2.12", want: viewHost{"192.0.2.12", "ip", ""}},
	}
	want := map[string]viewHost{} // by address
	for _, h := range hosts {
		id := uuid.New()
		want[h.ip] = h.want
		exec(`INSERT INTO hosts (id, ip_address, status, hostname, custom_name, device_id, first_seen, last_seen)
			VALUES ($1, $2, 'up', NULLIF($3, ''), NULLIF($4, ''), $5, NOW(), NOW())`, id, h.ip, h.hostname, h.custom, device)
		if h.ptr != "" {
			exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, h.ptr)
		}
		exec(`INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)`, id, group)
		exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name)
			VALUES ($1, $2, 443, 'tcp', 'open', 'https')`, scan, id)
		exec(`INSERT INTO certificates (host_id, port, not_after) VALUES ($1, 443, NOW() + INTERVAL '5 days')`, id)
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
		{"discovery changes", func() map[string]viewHost {
			return rows(object("/discovery/"+runB.String()+"/diff"), "new_hosts", "ip_address")
		}},
		{"discovery comparison", func() map[string]viewHost {
			return rows(object("/discovery/compare?run_a="+runA.String()+"&run_b="+runB.String()), "new_hosts", "ip_address")
		}},
		{"expiring certificates", func() map[string]viewHost {
			return rows(object("/certificates/expiring"), "certificates", "host_ip")
		}},
	} {
		t.Run(view.name, func(t *testing.T) { assert.Equal(t, want, view.rows()) })
	}

	t.Run("global search", func(t *testing.T) {
		labels := make([]string, 0, len(hosts))
		for _, hit := range object("/search?q=192.0.2")["results"].(map[string]any)["host"].([]any) {
			labels = append(labels, hit.(map[string]any)["label"].(string))
		}
		assert.ElementsMatch(t, []string{
			"192.0.2.10 (new.example.test)", "192.0.2.11 (Front desk)", "192.0.2.12",
		}, labels, strings.Join(labels, "\n"))
	})

	t.Run("group member search finds the name shown", func(t *testing.T) {
		found := rows(object("/groups/"+group.String()+"/hosts?search=NEW.example"), "data", "ip_address")
		assert.Equal(t, map[string]viewHost{"192.0.2.10": want["192.0.2.10"]}, found)
	})
}
