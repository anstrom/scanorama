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
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each view loads a host's names with its own queries. A host must still have
// one display name in all of them (#1951).
func TestDisplayName_SameInEveryView(t *testing.T) {
	const (
		typed = "nas"
		old   = "old.example.com"
		ptrA  = "a.example.com"
		ptrB  = "b.example.com"
	)
	type shown struct{ name, source string }
	cases := []struct {
		name             string
		ip               string
		hostname, source string
		custom, mdns     string
		snmp, cert, zone string
		ptrs             []string
		want             shown
	}{
		{name: "manual hostname, PTR record", ip: "192.0.2.10",
			hostname: typed, source: "manual", ptrs: []string{ptrA}, want: shown{typed, "manual"}},
		{name: "manual hostname, every other name", ip: "192.0.2.11",
			hostname: typed, source: "manual", mdns: "printer.local", snmp: "core-sw", cert: "web.example.com",
			ptrs: []string{ptrA}, want: shown{typed, "manual"}},
		{name: "manual hostname that looks generated", ip: "192.0.2.12",
			hostname: "host-12", source: "manual", ptrs: []string{ptrA}, want: shown{"host-12", "manual"}},
		{name: "custom name, manual hostname", ip: "192.0.2.13",
			hostname: typed, source: "manual", custom: "My NAS", want: shown{"My NAS", "custom"}},
		{name: "NULL-source hostname, other PTR record", ip: "192.0.2.14",
			hostname: old, ptrs: []string{ptrA}, want: shown{ptrA, "ptr"}},
		{name: "NULL-source hostname, the same PTR record", ip: "192.0.2.15",
			hostname: ptrB, ptrs: []string{ptrA, ptrB}, want: shown{ptrB, "ptr"}},
		{name: "NULL-source hostname, unusable PTR record", ip: "192.0.2.16",
			hostname: old, ptrs: []string{"dhcp-16.example.com"}, want: shown{old, "hostname"}},
		{name: "NULL-source hostname alone", ip: "192.0.2.17",
			hostname: old, want: shown{old, "hostname"}},
		{name: "ptr hostname, two PTR records", ip: "192.0.2.18",
			hostname: ptrB, source: "ptr", ptrs: []string{ptrA, ptrB}, want: shown{ptrB, "ptr"}},
		{name: "ptr hostname newer than the PTR records", ip: "192.0.2.19",
			hostname: "new.example.com", source: "ptr", ptrs: []string{ptrA, ptrB},
			want: shown{"new.example.com", "ptr"}},
		{name: "mdns hostname, mDNS name", ip: "192.0.2.20",
			hostname: "printer", source: "mdns", mdns: "printer.local", ptrs: []string{ptrA},
			want: shown{"printer", "mdns"}},
		{name: "snmp hostname, no SNMP name", ip: "192.0.2.21",
			hostname: "core-sw", source: "snmp", ptrs: []string{ptrA}, want: shown{"core-sw", "snmp"}},
		{name: "snmp hostname that is no sysName", ip: "192.0.2.26",
			hostname: strings.Repeat("x", 254), source: "snmp", ptrs: []string{ptrA}, want: shown{ptrA, "ptr"}},
		{name: "NULL-source hostname, blank PTR record", ip: "192.0.2.27",
			hostname: typed, ptrs: []string{"   "}, want: shown{typed, "hostname"}},
		{name: "ptr hostname, PTR record and zone name", ip: "192.0.2.28",
			hostname: ptrA, source: "ptr", ptrs: []string{ptrA}, zone: "zone.example.com",
			want: shown{"zone.example.com", "dns_zone"}},
		{name: "cert hostname DNS did not confirm", ip: "192.0.2.22",
			hostname: old, source: "cert", ptrs: []string{ptrA}, want: shown{ptrA, "ptr"}},
		{name: "hostname that looks generated alone", ip: "192.0.2.25",
			hostname: "dhcp-25.example.com", source: "ptr", want: shown{"192.0.2.25", "ip"}},
		{name: "no hostname, two PTR records", ip: "192.0.2.23",
			ptrs: []string{ptrB, ptrA}, want: shown{ptrA, "ptr"}},
		{name: "no hostname, no records", ip: "192.0.2.24", want: shown{"192.0.2.24", "ip"}},
	}

	database, handler := liveAPI(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	request := func(method, path, body string, status int) map[string]any {
		t.Helper()
		var reader io.Reader = http.NoBody
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, "/api/v1"+path, reader)
		req.Header.Set("X-API-Key", testKey)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		return raw
	}
	nameOf := func(raw map[string]any) shown {
		name, _ := raw["display_name"].(string)
		source, _ := raw["display_name_source"].(string)
		return shown{name, source}
	}

	exec(`INSERT INTO networks (name, cidr, discovery_method, is_active) VALUES ('test', '192.0.2.0/24', 'tcp', true)`)
	zoneID := uuid.New()
	exec(`INSERT INTO dns_zones (id, name, zone_name, provider) VALUES ($1, 'test', 'example.com', 'axfr')`, zoneID)
	addZoneName := func(name, ip string) {
		t.Helper()
		exec(`INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip)
			VALUES ($1, $2, 'A', $3, $4::inet)`, zoneID, name, ip, ip)
	}
	ids := make([]string, len(cases))
	for i, tc := range cases {
		id := uuid.New()
		ids[i] = id.String()
		exec(`INSERT INTO hosts (id, ip_address, status, hostname, hostname_source, custom_name, mdns_name)
			VALUES ($1, $2, 'up', NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''))`,
			id, tc.ip, tc.hostname, tc.source, tc.custom, tc.mdns)
		for _, name := range tc.ptrs {
			exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, name)
		}
		if tc.snmp != "" {
			exec(`INSERT INTO host_snmp_data (host_id, sys_name) VALUES ($1, $2)`, id, tc.snmp)
		}
		if tc.zone != "" {
			addZoneName(tc.zone, tc.ip)
		}
		if tc.cert != "" {
			exec(`INSERT INTO certificates (host_id, port, subject_cn, dns_names, dns_checked_at)
				VALUES ($1, 443, $2, $3, NOW())`, id, tc.cert, pq.Array([]string{tc.cert}))
		}
	}

	listed := map[string]map[string]any{}
	for _, row := range request(http.MethodGet, "/hosts?page_size=100", "", http.StatusOK)["data"].([]any) {
		h := row.(map[string]any)
		listed[h["id"].(string)] = h
	}
	overview := map[string]string{}
	networks := request(http.MethodGet, "/networks/address-map", "", http.StatusOK)["networks"].([]any)
	require.Len(t, networks, 1)
	for _, c := range networks[0].(map[string]any)["cells"].([]any) {
		cell := c.(map[string]any)
		name, _ := cell["name"].(string)
		overview[cell["host_id"].(string)] = name
	}
	cs := connect(t, handler, Options{})

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := ids[i]
			require.Contains(t, listed, id)
			assert.Equal(t, tc.want, nameOf(listed[id]), "host list")
			assert.Equal(t, tc.want, nameOf(request(http.MethodGet, "/hosts/"+id, "", http.StatusOK)), "host panel")
			customName, err := json.Marshal(map[string]string{"custom_name": tc.custom})
			require.NoError(t, err)
			for _, change := range []struct{ method, path, body string }{
				{http.MethodPut, "", `{"notes":"checked"}`},
				{http.MethodPut, "/tags", `{"tags":["checked"]}`},
				{http.MethodDelete, "/tags", `{"tags":["checked"]}`},
				{http.MethodPatch, "/custom-name", string(customName)},
				{http.MethodPut, "/os", `{"automatic":true}`},
				{http.MethodPut, "/device-type", `{"device_type":null}`},
				{http.MethodPost, "/device-type/reclassify", ""},
			} {
				changed := request(change.method, "/hosts/"+id+change.path, change.body, http.StatusOK)
				assert.Equal(t, tc.want, nameOf(changed), "%s %s", change.method, change.path)
			}

			wantName, wantMCP := tc.want.name, tc.want
			if tc.want.source == "ip" {
				wantName = "" // the overview and MCP show no name instead of the address
			}
			if tc.want.source == "ip" || tc.want.source == sourceCustom {
				wantMCP = shown{} // MCP shows the custom name in user_supplied
			}
			assert.Equal(t, wantName, overview[id], "overview")
			host := withNotice(t, call(t, cs, "get_host", map[string]any{"host_id": id}))
			untrusted, _ := host["untrusted"].(map[string]any)
			assert.Equal(t, wantMCP, nameOf(untrusted), "MCP get_host")
		})
	}

	addZoneName("made.example.com", "192.0.2.101")
	for _, tc := range []struct {
		body string
		want shown
	}{
		{`{"ip_address":"192.0.2.100","hostname":"nas"}`, shown{typed, "manual"}},
		{`{"ip_address":"192.0.2.101"}`, shown{"made.example.com", "dns_zone"}},
		{`{"ip_address":"192.0.2.102"}`, shown{"192.0.2.102", "ip"}},
	} {
		t.Run("created "+tc.body, func(t *testing.T) {
			created := request(http.MethodPost, "/hosts", tc.body, http.StatusCreated)
			assert.Equal(t, tc.want, nameOf(created), "created host")
			panel := request(http.MethodGet, "/hosts/"+created["id"].(string), "", http.StatusOK)
			assert.Equal(t, tc.want, nameOf(panel), "host panel")
			query := url.Values{"search": {created["ip_address"].(string)}}.Encode()
			rows := request(http.MethodGet, "/hosts?"+query, "", http.StatusOK)["data"].([]any)
			require.Len(t, rows, 1)
			assert.Equal(t, tc.want, nameOf(rows[0].(map[string]any)), "host list")
		})
	}
}
