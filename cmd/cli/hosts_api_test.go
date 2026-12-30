package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var hostsNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func hostSeen(ip, status string, ago time.Duration) hostRecord {
	seen := hostsNow.Add(-ago)
	return hostRecord{ID: "id-" + ip, IP: ip, Status: status, LastSeen: &seen}
}

// fakeHostsAPI serves GET /hosts (with the status filter and paging the real
// API applies) and records PUT /hosts/{id}.
type fakeHostsAPI struct {
	hosts    []hostRecord
	pageSize int
	queries  []string
	puts     map[string]map[string]any
	putFail  int
}

func (f *fakeHostsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/hosts":
		f.queries = append(f.queries, r.URL.RawQuery)
		matched := make([]hostRecord, 0)
		for i := range f.hosts {
			h := &f.hosts[i]
			if s := r.URL.Query().Get("status"); s != "" && h.Status != s {
				continue
			}
			// A bare address is a /32, as in the real network filter.
			if n := r.URL.Query().Get("network"); n != "" && h.IP != n && len(h.Addresses) == 0 {
				continue
			}
			matched = append(matched, *h)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		size := f.pageSize
		if size == 0 {
			size = len(matched) + 1
		}
		start, end := (page-1)*size, page*size
		if start > len(matched) {
			start = len(matched)
		}
		if end > len(matched) {
			end = len(matched)
		}
		writeTestJSON(w, http.StatusOK, map[string]any{
			"data":       matched[start:end],
			"pagination": map[string]any{"total_pages": (len(matched) + size - 1) / size},
		})
	case r.Method == http.MethodPut:
		if f.putFail != 0 {
			writeTestError(w, f.putFail, "update rejected")
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.puts[r.URL.Path] = body
		writeTestJSON(w, http.StatusOK, map[string]any{})
	default:
		writeTestError(w, http.StatusNotFound, "no such route")
	}
}

func newFakeHostsAPI(t *testing.T, hosts ...hostRecord) (*fakeHostsAPI, *APIClient) {
	t.Helper()
	api := &fakeHostsAPI{hosts: hosts, puts: map[string]map[string]any{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, &APIClient{baseURL: server.URL, apiKey: "test-key", httpClient: server.Client(), userAgent: "test"}
}

func TestDeviceAddresses(t *testing.T) {
	h := hostSeen("192.0.2.1", "up", time.Hour)
	h.Addresses = []hostAddress{{ID: h.ID, IP: h.IP}, {ID: "second", IP: "198.51.100.1", Status: "up"}}
	api, client := newFakeHostsAPI(t, h)
	var out bytes.Buffer
	require.NoError(t, hostsList(client, &out, HostFilters{}, hostsNow))
	require.Contains(t, out.String(), "192.0.2.1, 198.51.100.1")
	require.Contains(t, out.String(), "198.51.100.1  up  second")
	require.NoError(t, hostsSetIgnored(client, &out, "198.51.100.1", true))
	require.Contains(t, api.puts, "/hosts/second")
}

func TestHostsList_PendingMAC(t *testing.T) {
	host := hostSeen("192.0.2.5", "up", time.Hour)
	host.PendingMACConflicts, host.IsIgnored = 2, true
	api, client := newFakeHostsAPI(t, host, hostSeen("192.0.2.6", "up", time.Hour))
	api.pageSize = 1
	var out bytes.Buffer
	require.NoError(t, hostsList(client, &out, HostFilters{PendingMAC: true}, hostsNow))
	require.Len(t, api.queries, 2)
	for _, q := range api.queries {
		require.Contains(t, q, "pending_mac=true")
	}
	require.Contains(t, out.String(), "Pending MAC conflicts: 2")
}

func TestHostsList_TableAndSummary(t *testing.T) {
	up := hostSeen("192.168.1.10", "up", 2*time.Hour)
	up.DeviceType, up.OpenPorts, up.DiscoveryMethod = "unknown", 5, "arp"
	down := hostSeen("192.168.1.11", "down", 30*time.Hour)
	ignored := hostSeen("192.168.1.12", "up", time.Hour)
	ignored.IsIgnored = true
	_, client := newFakeHostsAPI(t, up, down, ignored)

	var out bytes.Buffer
	require.NoError(t, hostsList(client, &out, HostFilters{ShowIgnored: true}, hostsNow))

	got := out.String()
	assert.Contains(t, got, "Found 3 host(s)")
	assert.Contains(t, got, "192.168.1.10")
	assert.Contains(t, got, "arp")
	assert.Contains(t, got, "unknown", "the role is shown independently")
	assert.Contains(t, got, up.ID)
	assert.Contains(t, got, "YES")
	assert.Contains(t, got, "Summary: 2 up, 1 down, 1 ignored")
}

func TestHostsList_HidesIgnoredByDefault(t *testing.T) {
	ignored := hostSeen("192.168.1.12", "up", time.Hour)
	ignored.IsIgnored = true
	_, client := newFakeHostsAPI(t, hostSeen("192.168.1.10", "up", time.Hour), ignored)

	var out bytes.Buffer
	require.NoError(t, hostsList(client, &out, HostFilters{}, hostsNow))

	assert.Contains(t, out.String(), "Found 1 host(s)")
	assert.NotContains(t, out.String(), "192.168.1.12")
}

func TestHostsList_Filters(t *testing.T) {
	linux := hostSeen("10.0.0.1", "up", time.Hour)
	linux.Identity.OS.Shown = &identity.Shown{Family: new("Linux")}
	windows := hostSeen("10.0.0.2", "down", 48*time.Hour)
	windows.Identity.OS.Shown = &identity.Shown{Family: new("windows")}
	unseen := hostRecord{ID: "id-3", IP: "10.0.0.3", Status: "down"}
	unseen.OSApplicability = "general"
	api, client := newFakeHostsAPI(t, linux, windows, unseen)

	list := func(f HostFilters) string {
		var out bytes.Buffer
		require.NoError(t, hostsList(client, &out, f, hostsNow))
		return out.String()
	}

	got := list(HostFilters{OSFamily: "linux"})
	assert.Contains(t, got, "10.0.0.1", "the OS family filter ignores case")
	assert.NotContains(t, got, "10.0.0.2")

	got = list(HostFilters{OSFamily: "unknown"})
	assert.Contains(t, got, "10.0.0.3")
	assert.NotContains(t, got, "10.0.0.1")

	got = list(HostFilters{LastSeenDur: 24 * time.Hour})
	assert.Contains(t, got, "10.0.0.1")
	assert.NotContains(t, got, "10.0.0.2", "seen too long ago")
	assert.NotContains(t, got, "10.0.0.3", "never seen")

	got = list(HostFilters{Status: "down"})
	assert.NotContains(t, got, "10.0.0.1")
	assert.Contains(t, api.queries[len(api.queries)-1], "status=down", "the status filter is applied by the server")
}

func TestHostsList_Empty(t *testing.T) {
	_, client := newFakeHostsAPI(t)

	var out bytes.Buffer
	require.NoError(t, hostsList(client, &out, HostFilters{}, hostsNow))
	assert.Contains(t, out.String(), "No hosts found matching the specified criteria")
}

func TestFetchHosts_FollowsPagination(t *testing.T) {
	api, client := newFakeHostsAPI(t, hostSeen("10.0.0.1", "up", time.Hour),
		hostSeen("10.0.0.2", "up", time.Hour), hostSeen("10.0.0.3", "up", time.Hour))
	api.pageSize = 2

	hosts, err := fetchHosts(client, HostFilters{})
	require.NoError(t, err)
	assert.Len(t, hosts, 3)
	assert.Len(t, api.queries, 2)
}

func TestFetchHosts_ServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "database unavailable")
	}))
	t.Cleanup(server.Close)
	client := &APIClient{baseURL: server.URL, apiKey: "k", httpClient: server.Client(), userAgent: "test"}

	_, err := fetchHosts(client, HostFilters{})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "database unavailable", apiErr.Message)
}

func TestHostsSetIgnored(t *testing.T) {
	api, client := newFakeHostsAPI(t,
		hostSeen("192.168.1.1", "up", time.Hour), hostSeen("192.168.1.10", "up", time.Hour))

	var out bytes.Buffer
	require.NoError(t, hostsSetIgnored(client, &out, "192.168.1.1", true))
	assert.Equal(t, map[string]any{"active": false}, api.puts["/hosts/id-192.168.1.1"],
		"the exact address is updated, not 192.168.1.10 which the search also matches")
	assert.Contains(t, out.String(), "Host 192.168.1.1 has been marked as ignored")

	out.Reset()
	require.NoError(t, hostsSetIgnored(client, &out, "192.168.1.1", false))
	assert.Equal(t, map[string]any{"active": true}, api.puts["/hosts/id-192.168.1.1"])
	assert.Contains(t, out.String(), "Host 192.168.1.1 is no longer ignored")
}

func TestHostsSetIgnored_LooksUpTheExactAddress(t *testing.T) {
	api, client := newFakeHostsAPI(t, hostSeen("192.168.1.1", "up", time.Hour))

	var out bytes.Buffer
	require.NoError(t, hostsSetIgnored(client, &out, "192.168.1.1", true))
	assert.Contains(t, api.queries[len(api.queries)-1], "network=192.168.1.1")
	assert.NotContains(t, api.queries[len(api.queries)-1], "search=",
		"a substring search can bury the host among more than a page of partial matches")
	assert.Contains(t, api.puts, "/hosts/id-192.168.1.1")
}

func TestFetchHosts_SortsMostRecentlySeenFirst(t *testing.T) {
	never := hostRecord{ID: "n", IP: "10.0.0.9", Status: "down"}
	api, client := newFakeHostsAPI(t, never,
		hostSeen("10.0.0.2", "up", 3*time.Hour), hostSeen("10.0.0.3", "up", time.Hour),
		hostSeen("10.0.0.1", "up", 3*time.Hour))

	hosts, err := fetchHosts(client, HostFilters{})
	require.NoError(t, err)

	ips := make([]string, len(hosts))
	for i := range hosts {
		ips[i] = hosts[i].IP
	}
	assert.Equal(t, []string{"10.0.0.3", "10.0.0.1", "10.0.0.2", "10.0.0.9"}, ips,
		"newest first, ties by address, never-seen last")
	assert.Contains(t, api.queries[0], "sort_by=ip_address", "pages are fetched in an order that cannot shift")
	assert.Contains(t, api.queries[0], "page_size=100")
}

func TestHostsSetIgnored_Errors(t *testing.T) {
	api, client := newFakeHostsAPI(t, hostSeen("192.168.1.1", "up", time.Hour))
	var out bytes.Buffer

	err := hostsSetIgnored(client, &out, "not-an-ip", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid IP address 'not-an-ip'")

	err = hostsSetIgnored(client, &out, "10.9.9.9", true)
	require.Error(t, err)
	assert.Equal(t, "host 10.9.9.9 not found", err.Error())
	assert.Empty(t, api.puts)

	api.putFail = http.StatusInternalServerError
	err = hostsSetIgnored(client, &out, "192.168.1.1", true)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
}

func TestBuildHostsFilters(t *testing.T) {
	reset := func() { hostsStatus, hostsOSFamily, hostsLastSeen, hostsShowIgnored = "", "", "", false }
	t.Cleanup(reset)

	reset()
	f, err := buildHostsFilters()
	require.NoError(t, err)
	assert.Equal(t, HostFilters{}, f)

	hostsStatus, hostsOSFamily, hostsLastSeen, hostsShowIgnored = "up", "linux", "7d", true
	f, err = buildHostsFilters()
	require.NoError(t, err)
	assert.Equal(t, HostFilters{Status: "up", OSFamily: "linux", LastSeenDur: 7 * 24 * time.Hour, ShowIgnored: true}, f)

	for _, bad := range []func(){
		func() { hostsStatus = "sideways" },
		func() { hostsOSFamily = "beos" },
		func() { hostsLastSeen = "soon" },
	} {
		reset()
		bad()
		_, err = buildHostsFilters()
		require.Error(t, err)
	}
}

// --status takes every status the API filters on and passes it on.
func TestHostsStatusFlag(t *testing.T) {
	reset := func() { hostsStatus, hostsOSFamily, hostsLastSeen, hostsShowIgnored = "", "", "", false }
	t.Cleanup(reset)
	reset()

	for _, status := range []string{"up", "down", "unknown", "gone"} {
		hostsStatus = status
		filters, err := buildHostsFilters()
		require.NoError(t, err, status)

		api, client := newFakeHostsAPI(t)
		_, err = fetchHosts(client, filters)
		require.NoError(t, err)
		assert.Contains(t, api.queries[0], "status="+status)
	}

	hostsStatus = "sideways"
	_, err := buildHostsFilters()
	require.EqualError(t, err, "invalid status 'sideways'. Valid statuses: up, down, unknown, gone")

	assert.Contains(t, hostsCmd.Flags().Lookup("status").Usage, "up, down, unknown, gone")
}

func TestDisplayHosts_SummaryCountsEachStatus(t *testing.T) {
	now := time.Now()
	hosts := []hostRecord{
		hostSeen("10.0.0.1", "up", time.Hour),
		hostSeen("10.0.0.2", "down", time.Hour),
		hostSeen("10.0.0.3", "gone", time.Hour),
		hostSeen("10.0.0.4", "unknown", time.Hour),
		hostSeen("10.0.0.5", "unknown", time.Hour),
	}
	var out bytes.Buffer
	displayHosts(&out, hosts, now)
	assert.Contains(t, out.String(), "Summary: 1 up, 1 down, 1 gone, 2 unknown\n")

	out.Reset()
	displayHosts(&out, hosts[:1], now)
	assert.Contains(t, out.String(), "Summary: 1 up, 0 down\n")
}

func TestHostsOSFlag(t *testing.T) {
	old := hostsOSFamily
	t.Cleanup(func() { hostsOSFamily = old })
	families := []string{"Linux", "Windows", "macOS", "iOS", "Android", "BSD", "Embedded", "Other", "unknown"}
	for _, family := range families {
		hostsOSFamily = family
		filters, err := buildHostsFilters()
		require.NoError(t, err)
		api, client := newFakeHostsAPI(t, hostRecord{}, hostRecord{})
		api.pageSize = 1
		_, err = fetchHosts(client, filters)
		require.NoError(t, err)
		require.Len(t, api.queries, 2)
		for _, query := range api.queries {
			assert.Contains(t, query, "os="+strings.ToLower(family))
		}
		assert.Contains(t, hostsCmd.Flags().Lookup("os").Usage, strings.ToLower(family))
	}
}

func TestDisplayHostMDNS(t *testing.T) {
	var hosts []hostRecord
	require.NoError(t, json.Unmarshal([]byte(`[
 {"ip_address":"192.0.2.5","device_type":"printer","mdns_model":"Obsolete",
 "identity":{"hardware":{"state":"accepted","label":"Example Printer",
 "shown":{"label":"Example Printer","source":"operator"},"source":"operator","scope":{"type":"host"}}},
 "mdns_services":[{"type":"_ipp._tcp","port":631,"model":"Example Model"}]},
 {"ip_address":"192.0.2.7","unrecognized_mdns_types":["_lab._udp"]},
 {"ip_address":"192.0.2.6"}]`), &hosts))
	var out bytes.Buffer
	hosts[0].PendingMACConflicts = 2
	displayHostMDNS(&out, hosts)
	require.Contains(t, out.String(), "Pending MAC conflicts: 2")
	require.Contains(t, out.String(), "Example Printer")
	require.NotContains(t, out.String(), "Obsolete")
	require.Contains(t, out.String(), "_ipp._tcp:631  Example Model")
	require.Contains(t, out.String(), "Unrecognized: _lab._udp")
	require.NotContains(t, out.String(), "192.0.2.6")
}

func TestPlatformHintsOutput(t *testing.T) {
	var hosts []hostRecord
	require.NoError(t, json.Unmarshal([]byte(`[{"ip_address":"192.0.2.1","platform_hints":[
 {"name":"Kubernetes","role":"API server","shared_address":true,
 "evidence":["TLS SAN kubernetes.default"]}]}]`), &hosts))
	var out bytes.Buffer
	hosts[0].PendingMACConflicts = 2
	displayPlatforms(&out, hosts)
	require.Contains(t, out.String(), "Pending MAC conflicts: 2")
	require.Contains(t, out.String(),
		"Possible Kubernetes (API server) [VIP or shared MAC]  TLS SAN kubernetes.default")
}

func TestHostsFirmwareFilter(t *testing.T) {
	old := hostsOSFamily
	t.Cleanup(func() { hostsOSFamily = old })
	hostsOSFamily = "DSM"
	filters, err := buildHostsFilters()
	require.NoError(t, err)
	var hosts []hostRecord
	require.NoError(t, json.Unmarshal([]byte(`[
		{"ip_address":"192.0.2.1","os_applicability":"embedded",
		 "identity":{"os":{"state":"accepted","product_id":"synology-dsm","label":"DSM",
		 "shown":{"label":"DSM","target":{"product_id":"synology-dsm","label":"DSM"}}}}},
		{"ip_address":"192.0.2.2","os_applicability":"embedded","identity":{"os":{"state":"unidentified"}}},
		{"ip_address":"192.0.2.3","os_applicability":"general"},
		{"ip_address":"192.0.2.4","kubernetes_role":"service_address","identity":{"os":{"state":"unidentified"}}}
	]`), &hosts))
	assert.Equal(t, hosts[:1], filterHosts(hosts, filters, hostsNow))
	missing := filterHosts(hosts, HostFilters{OSFamily: "unknown"}, hostsNow)
	require.Len(t, missing, 1)
	assert.Equal(t, "192.0.2.3", missing[0].IP)
	var out bytes.Buffer
	displayHosts(&out, hosts[1:2], hostsNow)
	displayHosts(&out, hosts[3:], hostsNow)
	assert.NotContains(t, out.String(), "OS [")
}
