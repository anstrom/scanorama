package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apiCall is one request the fake API received.
type apiCall struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// fakeNetworksAPI serves just enough of the networks API for the CLI: a
// paginated, filterable network list and canned responses per route.
type fakeNetworksAPI struct {
	t        *testing.T
	networks []apiNetwork
	// routes maps "METHOD /path" to a handler for everything except the list.
	routes map[string]http.HandlerFunc
	// pageSize overrides the requested page size, to force several pages.
	pageSize int

	mu    sync.Mutex
	calls []apiCall
}

func (f *fakeNetworksAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := apiCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
	if r.Body != nil && r.ContentLength > 0 {
		_ = json.NewDecoder(r.Body).Decode(&call.Body)
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()

	assert.Equal(f.t, "test-key", r.Header.Get("X-API-Key"), "every request must carry the API key")

	if h, ok := f.routes[r.Method+" "+r.URL.Path]; ok {
		h(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/networks" {
		f.listNetworks(w, r)
		return
	}
	writeTestError(w, http.StatusNotFound, "no such route "+r.URL.Path)
}

func (f *fakeNetworksAPI) listNetworks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	matched := make([]apiNetwork, 0)
	for i := range f.networks {
		n := &f.networks[i]
		if q.Get("show_inactive") != "true" && !n.IsActive {
			continue
		}
		if name := q.Get("name"); name != "" && !strings.Contains(strings.ToLower(n.Name), strings.ToLower(name)) {
			continue
		}
		matched = append(matched, *n)
	}

	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("page_size"))
	if f.pageSize > 0 {
		size = f.pageSize
	}
	start := min((page-1)*size, len(matched))
	end := min(start+size, len(matched))
	writeTestJSON(w, http.StatusOK, map[string]any{
		"data": matched[start:end],
		"pagination": map[string]int{
			"page": page, "page_size": size, "total_items": len(matched),
			"total_pages": (len(matched) + size - 1) / size,
		},
	})
}

func (f *fakeNetworksAPI) recorded() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]apiCall(nil), f.calls...)
}

// lastCall returns the most recent call with the given method.
func (f *fakeNetworksAPI) lastCall(method string) apiCall {
	calls := f.recorded()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Method == method {
			return calls[i]
		}
	}
	f.t.Fatalf("no %s request was made; calls: %+v", method, calls)
	return apiCall{}
}

// writeTestError writes an error the way the server's writeError does: the
// HTTP status text in "error" and the reason in "message".
func writeTestError(w http.ResponseWriter, status int, message string) {
	writeTestJSON(w, status, map[string]string{"error": http.StatusText(status), "message": message})
}

func writeTestJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func newFakeNetworksAPI(t *testing.T, networks ...apiNetwork) (*fakeNetworksAPI, *APIClient) {
	t.Helper()
	api := &fakeNetworksAPI{t: t, networks: networks, routes: map[string]http.HandlerFunc{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, &APIClient{baseURL: server.URL, apiKey: "test-key", httpClient: server.Client(), userAgent: "test"}
}

func testNetwork(id, name, cidr string, active bool) apiNetwork {
	return apiNetwork{
		ID: id, Name: name, CIDR: cidr, DiscoveryMethod: "ping",
		IsActive: active, ScanEnabled: active, HostCount: 10, ActiveHostCount: 4,
	}
}

func TestNetworksList(t *testing.T) {
	api, client := newFakeNetworksAPI(t,
		testNetwork("id-1", "office", "10.0.0.0/24", true),
		testNetwork("id-2", "lab", "10.0.1.0/24", false),
	)
	var out bytes.Buffer

	require.NoError(t, networksList(client, &out, false))

	assert.Contains(t, out.String(), "Found 1 network(s)")
	assert.Contains(t, out.String(), "office")
	assert.NotContains(t, out.String(), "lab", "inactive networks are hidden by default")
	assert.NotContains(t, api.lastCall(http.MethodGet).Query, "show_inactive")

	out.Reset()
	require.NoError(t, networksList(client, &out, true))
	assert.Contains(t, out.String(), "Found 2 network(s)")
	assert.Contains(t, out.String(), "Summary: 2 total networks, 1 active, 20 total hosts, 8 active hosts")
	assert.Contains(t, api.lastCall(http.MethodGet).Query, "show_inactive=true")
}

func TestNetworksList_Empty(t *testing.T) {
	_, client := newFakeNetworksAPI(t)
	var out bytes.Buffer

	require.NoError(t, networksList(client, &out, false))

	assert.Equal(t, "No networks found\n", out.String())
}

// The API serves at most 100 networks per page; the CLI must fetch them all.
func TestFetchNetworks_FollowsPagination(t *testing.T) {
	networks := make([]apiNetwork, 0, 5)
	for i := range 5 {
		networks = append(networks, testNetwork(fmt.Sprintf("id-%d", i), fmt.Sprintf("net-%d", i), "10.0.0.0/24", true))
	}
	api, client := newFakeNetworksAPI(t, networks...)
	api.pageSize = 2

	got, err := fetchNetworks(client, false, "")

	require.NoError(t, err)
	require.Len(t, got, 5)
	assert.Equal(t, "net-4", got[4].Name)
	assert.Len(t, api.recorded(), 3, "5 networks at 2 per page is 3 requests")
}

func TestFetchNetworks_ServerError(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["GET /networks"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "database down")
	}

	_, err := fetchNetworks(client, false, "")

	require.Error(t, err)
	assert.True(t, isAPIStatus(err, http.StatusInternalServerError))
	assert.Contains(t, err.Error(), "database down")
}

// The API's name filter is a substring match; the CLI addresses a network by
// its exact name, active or not.
func TestFindNetworkByName_ExactMatchIncludingInactive(t *testing.T) {
	_, client := newFakeNetworksAPI(t,
		testNetwork("id-1", "office-annex", "10.0.2.0/24", true),
		testNetwork("id-2", "office", "10.0.0.0/24", false),
	)

	got, err := findNetworkByName(client, "office")
	require.NoError(t, err)
	assert.Equal(t, "id-2", got.ID)

	_, err = findNetworkByName(client, "offic")
	require.Error(t, err)
	assert.Equal(t, "network 'offic' not found", err.Error())
}

func TestValidateNetworkAdd(t *testing.T) {
	opts := networkAddOptions{CIDR: "10.0.0.7/24", Method: "arp"}
	require.NoError(t, validateNetworkAdd(&opts))
	assert.Equal(t, "10.0.0.0/24", opts.CIDR, "host bits are dropped")

	err := validateNetworkAdd(&networkAddOptions{CIDR: "not-a-cidr", Method: "ping"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid CIDR 'not-a-cidr'")

	// #1282: the CLI takes the API's method names, and tcp_connect as tcp.
	for method, want := range map[string]string{
		"ping": "ping", "tcp": "tcp", "arp": "arp", "icmp": "icmp", "dns": "dns", "tcp_connect": "tcp",
	} {
		opts := networkAddOptions{CIDR: "10.0.0.0/24", Method: method}
		require.NoError(t, validateNetworkAdd(&opts), method)
		assert.Equal(t, want, opts.Method, method)
	}
	err = validateNetworkAdd(&networkAddOptions{CIDR: "10.0.0.0/24", Method: "udp"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid discovery method 'udp'. Valid methods: ping, tcp, arp, icmp, dns")

	// The server refuses a single host as a network; say so before asking it.
	for _, cidr := range []string{"10.0.0.7/32", "2001:db8::1/128"} {
		err = validateNetworkAdd(&networkAddOptions{CIDR: cidr, Method: "ping"})
		require.Error(t, err, cidr)
		assert.Contains(t, err.Error(), "is a single host, not a network")
	}
}

func TestNetworksAdd(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["POST /networks"] = func(w http.ResponseWriter, _ *http.Request) {
		created := testNetwork("new-id", "office", "10.0.0.0/24", true)
		created.DiscoveryMethod = "arp"
		writeTestJSON(w, http.StatusCreated, created)
	}
	var out bytes.Buffer

	err := networksAdd(client, &out, &networkAddOptions{
		Name: "office", CIDR: "10.0.0.0/24", Method: "arp", Description: "main site",
		Active: true, ScanEnabled: false, Verbose: true,
	})

	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"name": "office", "cidr": "10.0.0.0/24", "discovery_method": "arp",
		"description": "main site", "is_active": true, "scan_enabled": false,
	}, api.lastCall(http.MethodPost).Body)
	assert.Contains(t, out.String(), "Network 'office' (10.0.0.0/24) added successfully")
	assert.Contains(t, out.String(), "Network ID: new-id")
}

func TestNetworksAdd_OmitsEmptyDescription(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["POST /networks"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusCreated, testNetwork("new-id", "office", "10.0.0.0/24", true))
	}
	var out bytes.Buffer

	opts := &networkAddOptions{Name: "office", CIDR: "10.0.0.0/24", Method: "ping"}
	require.NoError(t, networksAdd(client, &out, opts))

	assert.NotContains(t, api.lastCall(http.MethodPost).Body, "description")
	assert.NotContains(t, out.String(), "Network ID", "the ID is shown only with --verbose")
}

func TestNetworksAdd_Errors(t *testing.T) {
	tests := map[string]struct {
		status int
		msg    string
	}{
		"duplicate":    {http.StatusConflict, "a network with that name or CIDR already exists"},
		"busy":         {http.StatusConflict, "Host inventory is busy. Retry the network change."},
		"bad request":  {http.StatusBadRequest, "cidr is invalid"},
		"server error": {http.StatusInternalServerError, "cidr is invalid"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api, client := newFakeNetworksAPI(t)
			api.routes["POST /networks"] = func(w http.ResponseWriter, _ *http.Request) {
				writeTestError(w, tt.status, tt.msg)
			}
			var out bytes.Buffer

			err := networksAdd(client, &out, &networkAddOptions{Name: "office", CIDR: "10.0.0.0/24", Method: "ping"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.msg)
			assert.Empty(t, out.String())
		})
	}
}

func TestNetworksRemove(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", false))
	api.routes["DELETE /networks/id-1"] = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}
	var out bytes.Buffer

	require.NoError(t, networksRemove(client, &out, "office"))

	assert.Equal(t, "/networks/id-1", api.lastCall(http.MethodDelete).Path)
	assert.Equal(t, "Network 'office' (10.0.0.0/24) removed successfully\n", out.String())
}

func TestNetworksRemove_DeleteFails(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	api.routes["DELETE /networks/id-1"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "failed to delete network: connection reset")
	}
	var out bytes.Buffer

	err := networksRemove(client, &out, "office")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to delete network: connection reset")
	assert.Empty(t, out.String(), "nothing is reported as removed")
}

func TestNetworksRemove_UnknownNameDeletesNothing(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	var out bytes.Buffer

	err := networksRemove(client, &out, "lab")

	require.Error(t, err)
	assert.Equal(t, "network 'lab' not found", err.Error())
	for _, call := range api.recorded() {
		assert.NotEqual(t, http.MethodDelete, call.Method)
	}
}

func TestNetworksShow(t *testing.T) {
	network := testNetwork("id-1", "office", "192.168.1.0/24", true)
	description := "main site"
	network.Description = &description
	_, client := newFakeNetworksAPI(t, network)
	var out bytes.Buffer

	require.NoError(t, networksShow(client, &out, "office"))

	for _, want := range []string{
		"ID: id-1", "Name: office", "CIDR: 192.168.1.0/24", "Description: main site",
		"Total Hosts: 10", "Active Hosts: 4", "Last Discovery: Never",
		"Network: 192.168.1.0", "Netmask: 255.255.255.0", "Broadcast: 192.168.1.255", "Usable Addresses: 254",
	} {
		assert.Contains(t, out.String(), want)
	}

	require.Error(t, networksShow(client, &out, "missing"))
}

func TestNetworksSetEnabled(t *testing.T) {
	for action, enabled := range map[string]bool{"enable": true, "disable": false} {
		t.Run(action, func(t *testing.T) {
			api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", !enabled))
			api.routes["POST /networks/id-1/"+action] = func(w http.ResponseWriter, _ *http.Request) {
				writeTestJSON(w, http.StatusOK, testNetwork("id-1", "office", "10.0.0.0/24", enabled))
			}
			var out bytes.Buffer

			require.NoError(t, networksSetEnabled(client, &out, "office", enabled))

			assert.Equal(t, "/networks/id-1/"+action, api.lastCall(http.MethodPost).Path)
			assert.Equal(t, "Network 'office' "+action+"d successfully\n", out.String())
		})
	}
}

func TestNetworksSetEnabled_Errors(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	api.routes["POST /networks/id-1/disable"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "boom")
	}
	var out bytes.Buffer

	require.Error(t, networksSetEnabled(client, &out, "missing", true))
	err := networksSetEnabled(client, &out, "office", false)
	require.Error(t, err)
	assert.True(t, isAPIStatus(err, http.StatusInternalServerError))
	assert.Empty(t, out.String())
}

func TestNetworksRename(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	api.routes["PUT /networks/id-1/rename"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, testNetwork("id-1", "hq", "10.0.0.0/24", true))
	}
	var out bytes.Buffer

	require.NoError(t, networksRename(client, &out, "office", "hq"))

	assert.Equal(t, map[string]any{"new_name": "hq"}, api.lastCall(http.MethodPut).Body)
	assert.Contains(t, out.String(), "Network 'office' renamed to 'hq' successfully")
	assert.Contains(t, out.String(), "Network ID: id-1, CIDR: 10.0.0.0/24")
}

func TestNetworksRename_Errors(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	api.routes["PUT /networks/id-1/rename"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusConflict, "Network range changed. Reload it and retry.")
	}
	var out bytes.Buffer

	err := networksRename(client, &out, "office", "lab")
	require.Error(t, err)
	assert.ErrorContains(t, err, "Network range changed. Reload it and retry.")
	assert.NotContains(t, err.Error(), "already exists")

	err = networksRename(client, &out, "missing", "lab")
	require.Error(t, err)
	assert.Equal(t, "network 'missing' not found", err.Error())
	assert.Empty(t, out.String())
}

func exclusionsRoute(exclusions ...apiExclusion) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if exclusions == nil {
			exclusions = []apiExclusion{}
		}
		writeTestJSON(w, http.StatusOK, exclusions)
	}
}

func TestNetworkExclusionsList(t *testing.T) {
	owner := "id-1"
	reason := "printer"
	api, client := newFakeNetworksAPI(t,
		testNetwork("id-1", "office", "10.0.0.0/24", true),
		testNetwork("id-2", "lab", "10.0.1.0/24", false),
	)
	api.routes["GET /exclusions"] = exclusionsRoute(apiExclusion{ID: "ex-global", ExcludedCIDR: "10.9.9.9/32"})
	api.routes["GET /networks/id-1/exclusions"] = exclusionsRoute(
		apiExclusion{ID: "ex-office", NetworkID: &owner, ExcludedCIDR: "10.0.0.9/32", Reason: &reason})
	api.routes["GET /networks/id-2/exclusions"] = exclusionsRoute()

	t.Run("global only", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, networkExclusionsList(client, &out, "", true))
		assert.Contains(t, out.String(), "ex-global")
		assert.NotContains(t, out.String(), "ex-office")
		assert.Contains(t, out.String(), "Summary: 1 global exclusions, 0 network-specific exclusions")
	})

	t.Run("one network", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, networkExclusionsList(client, &out, "office", false))
		assert.Contains(t, out.String(), "ex-office")
		assert.Contains(t, out.String(), "printer")
		assert.NotContains(t, out.String(), "ex-global")
	})

	t.Run("everything, inactive networks included", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, networkExclusionsList(client, &out, "", false))
		assert.Contains(t, out.String(), "Found 2 exclusion(s)")
		assert.Contains(t, out.String(), "Summary: 1 global exclusions, 1 network-specific exclusions")
	})

	t.Run("none", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, networkExclusionsList(client, &out, "lab", false))
		assert.Equal(t, "No network exclusions found\n", out.String())
	})

	t.Run("unknown network", func(t *testing.T) {
		var out bytes.Buffer
		err := networkExclusionsList(client, &out, "missing", false)
		require.Error(t, err)
		assert.Equal(t, "network 'missing' not found", err.Error())
	})
}

// The server sends null, not [], for a scope with no exclusions.
func TestFetchExclusions_NullBody(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["GET /exclusions"] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("null\n"))
	}
	var out bytes.Buffer

	require.NoError(t, networkExclusionsList(client, &out, "", true))

	assert.Equal(t, "No network exclusions found\n", out.String())
}

func TestNetworkExclusionsList_PerNetworkFetchFails(t *testing.T) {
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	api.routes["GET /exclusions"] = exclusionsRoute()
	api.routes["GET /networks/id-1/exclusions"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "failed to query exclusions")
	}
	var out bytes.Buffer

	err := networkExclusionsList(client, &out, "", false)

	require.Error(t, err)
	assert.Empty(t, out.String(), "a partial list must not be shown as the full list")
}

func TestValidateExclusionAdd(t *testing.T) {
	opts := exclusionAddOptions{CIDR: "10.0.0.9"}
	require.NoError(t, validateExclusionAdd(&opts))
	assert.Equal(t, "10.0.0.9/32", opts.CIDR, "a bare IP becomes a /32")

	opts = exclusionAddOptions{CIDR: "10.0.0.0/24"}
	require.NoError(t, validateExclusionAdd(&opts))
	assert.Equal(t, "10.0.0.0/24", opts.CIDR)

	// 10.0.0.9/24 may mean the host or the whole /24: excluding the /24
	// would skip 254 hosts, so the CLI asks rather than guess (#1281).
	err := validateExclusionAdd(&exclusionAddOptions{CIDR: "10.0.0.9/24"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "use 10.0.0.0/24 for the range or 10.0.0.9/32 for the host")

	require.Error(t, validateExclusionAdd(&exclusionAddOptions{CIDR: "nope"}))

	err = validateExclusionAdd(&exclusionAddOptions{CIDR: "10.0.0.0/24", NetworkName: "office", Global: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both --network and --global")
}

func TestNetworkExclusionsAdd(t *testing.T) {
	owner := "id-1"
	api, client := newFakeNetworksAPI(t, testNetwork("id-1", "office", "10.0.0.0/24", true))
	created := func(networkID *string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusCreated,
				apiExclusion{ID: "ex-new", NetworkID: networkID, ExcludedCIDR: "10.0.0.9/32"})
		}
	}
	api.routes["POST /exclusions"] = created(nil)
	api.routes["POST /networks/id-1/exclusions"] = created(&owner)

	t.Run("global", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, networkExclusionsAdd(client, &out, &exclusionAddOptions{CIDR: "10.0.0.9/32"}))
		call := api.lastCall(http.MethodPost)
		assert.Equal(t, "/exclusions", call.Path)
		assert.Equal(t, map[string]any{"excluded_cidr": "10.0.0.9/32"}, call.Body)
		assert.Contains(t, out.String(), "Scope: global")
		assert.NotContains(t, out.String(), "Exclusion ID")
	})

	t.Run("network", func(t *testing.T) {
		var out bytes.Buffer
		err := networkExclusionsAdd(client, &out, &exclusionAddOptions{
			NetworkName: "office", CIDR: "10.0.0.9/32", Reason: "printer", Verbose: true,
		})
		require.NoError(t, err)
		call := api.lastCall(http.MethodPost)
		assert.Equal(t, "/networks/id-1/exclusions", call.Path)
		assert.Equal(t, map[string]any{"excluded_cidr": "10.0.0.9/32", "reason": "printer"}, call.Body)
		assert.Contains(t, out.String(), "Scope: network 'office'")
		assert.Contains(t, out.String(), "Reason: printer")
		assert.Contains(t, out.String(), "Exclusion ID: ex-new")
	})

	t.Run("unknown network", func(t *testing.T) {
		var out bytes.Buffer
		err := networkExclusionsAdd(client, &out, &exclusionAddOptions{NetworkName: "missing", CIDR: "10.0.0.9/32"})
		require.Error(t, err)
		assert.Empty(t, out.String())
	})

	t.Run("server rejects it", func(t *testing.T) {
		api.routes["POST /exclusions"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestError(w, http.StatusBadRequest, "excluded_cidr is not a valid CIDR")
		}
		var out bytes.Buffer
		err := networkExclusionsAdd(client, &out, &exclusionAddOptions{CIDR: "10.0.0.9/32"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "excluded_cidr is not a valid CIDR")
		assert.Empty(t, out.String())
	})
}

func TestNetworkExclusionsRemove(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["DELETE /exclusions/ex-1"] = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}
	api.routes["DELETE /exclusions/ex-gone"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusNotFound, "not found")
	}
	var out bytes.Buffer

	require.NoError(t, networkExclusionsRemove(client, &out, "ex-1"))
	assert.Equal(t, "Exclusion ex-1 removed successfully\n", out.String())

	err := networkExclusionsRemove(client, &out, "ex-gone")
	require.Error(t, err)
	assert.Equal(t, "exclusion with ID 'ex-gone' not found", err.Error())
}

func TestNetworksStats(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["GET /networks/stats"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"networks":   map[string]int{"total": 5, "active": 4, "scan_enabled": 3},
			"hosts":      map[string]int{"total": 40, "active": 31},
			"exclusions": map[string]int{"total": 7, "global": 2, "network": 5},
		})
	}
	var out bytes.Buffer

	require.NoError(t, networksStats(client, &out))

	for _, want := range []string{
		"Total Networks:        5", "Active Networks:       4", "Scan Enabled:          3",
		"Inactive Networks:     1", "Total Hosts:           40", "Active Hosts:          31",
		"Inactive Hosts:        9", "Total Exclusions:      7", "Global Exclusions:     2",
		"Network Exclusions:    5",
	} {
		assert.Contains(t, out.String(), want)
	}

	api.routes["GET /networks/stats"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "boom")
	}
	require.Error(t, networksStats(client, &out))
}

func TestNetworkNameCompletions(t *testing.T) {
	_, client := newFakeNetworksAPI(t,
		testNetwork("id-1", "office", "10.0.0.0/24", true),
		testNetwork("id-2", "Office-annex", "10.0.2.0/24", false),
		testNetwork("id-3", "back-office", "10.0.3.0/24", true),
	)

	assert.Equal(t, []string{"office", "Office-annex"}, networkNameCompletions(client, "off", 20),
		"prefix match, case-insensitive, inactive included; substring-only matches left out")
	assert.Equal(t, []string{"office"}, networkNameCompletions(client, "off", 1))
}

// Completion runs on every keypress of a tab; it must stay silent on failure.
func TestNetworkNameCompletions_ErrorYieldsNothing(t *testing.T) {
	api, client := newFakeNetworksAPI(t)
	api.routes["GET /networks"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusUnauthorized, "bad key")
	}

	assert.Empty(t, networkNameCompletions(client, "off", 20))
}

func TestReportCommandError(t *testing.T) {
	var errOut bytes.Buffer

	reportCommandError(&errOut, "show network", fmt.Errorf("network 'lab' not found"))

	assert.Equal(t, "Error: network 'lab' not found\n", errOut.String(),
		"an error the command produced is printed without an operation prefix")
}

// #1282: discover --method and the completions offer the API's method names.
func TestNormalizeDiscoveryMethod(t *testing.T) {
	got, err := normalizeDiscoveryMethod("dns")
	require.NoError(t, err)
	assert.Equal(t, "dns", got)

	got, err = normalizeDiscoveryMethod("tcp_connect")
	require.NoError(t, err)
	assert.Equal(t, "tcp", got)

	_, err = normalizeDiscoveryMethod("syn")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Valid methods: ping, tcp, arp, icmp, dns")

	completions, _ := completeDiscoveryMethods(nil, nil, "")
	assert.Equal(t, []string{"ping", "tcp", "arp", "icmp", "dns"}, completions)
}
