package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDiscoveryAPI serves the endpoints the discover command calls. Every job
// it creates is "job-N" and reports the statuses in jobStatuses in turn.
type fakeDiscoveryAPI struct {
	networks    []apiNetwork
	jobStatuses []apiDiscoveryJob
	calls       []string
	bodies      map[string]map[string]any
	fail        map[string]int
	jobs        int
	// exclusions is what a sweep of any targets must skip, and
	// exclusionTargets the targets each request for it named.
	exclusions       []string
	exclusionTargets []string
	// busyPolls is how many more times the list of running discoveries shows
	// one of busyNetwork. Imports are refused with 409 while it does.
	busyPolls   int
	busyNetwork string
	// importAnswer is the job an import is answered with; its ID is set.
	importAnswer apiDiscoveryJob
	// drop lists the requests whose connection is closed without an answer.
	drop map[string]bool
}

func (f *fakeDiscoveryAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, key)
	if f.drop[key] {
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
		return
	}
	if status, ok := f.fail[key]; ok {
		writeTestError(w, status, "rejected")
		return
	}
	if r.Method == http.MethodPost {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			f.bodies[key] = body
		}
	}
	newJob := func() apiDiscoveryJob {
		f.jobs++
		return apiDiscoveryJob{ID: "job-" + string(rune('0'+f.jobs)), Status: "running"}
	}

	switch {
	case key == "GET /networks":
		active := make([]apiNetwork, 0)
		for i := range f.networks {
			if f.networks[i].IsActive || r.URL.Query().Get("show_inactive") == "true" {
				active = append(active, f.networks[i])
			}
		}
		writeTestJSON(w, http.StatusOK, map[string]any{"data": active, "pagination": map[string]any{"total_pages": 1}})
	case key == "POST /networks":
		created := testNetwork("net-new", "new", "10.5.0.0/24", true)
		f.networks = append(f.networks, created)
		writeTestJSON(w, http.StatusCreated, created)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/discover"):
		writeTestJSON(w, http.StatusAccepted, newJob())
	case key == "GET /exclusions/applicable":
		f.exclusionTargets = append(f.exclusionTargets, r.URL.Query().Get("targets"))
		writeTestJSON(w, http.StatusOK, map[string]any{"exclusions": f.exclusions})
	case key == "GET /scans/import/snapshot":
		writeTestJSON(w, http.StatusOK, map[string]string{"snapshot": "12:15:13"})
	case key == "POST /discovery/mdns":
		writeTestJSON(w, http.StatusOK, map[string]int{
			"saved": 1, "skipped": 1, "unknown_endpoints": 1, "known_listings": 1,
		})
	case key == "POST /discovery/import" && f.busyPolls > 0:
		writeTestError(w, http.StatusConflict, "network already has a discovery job running")
	case key == "POST /discovery/import":
		job := f.importAnswer
		job.ID = newJob().ID
		writeTestJSON(w, http.StatusCreated, job)
	case key == "GET /discovery":
		running := make([]map[string]any, 0)
		if f.busyPolls > 0 && r.URL.Query().Get("status") == "running" {
			f.busyPolls--
			running = append(running, map[string]any{"networks": []string{f.busyNetwork}, "status": "running"})
		}
		writeTestJSON(w, http.StatusOK, map[string]any{"data": running})
	case key == "POST /discovery":
		job := newJob()
		job.Status = "pending"
		writeTestJSON(w, http.StatusCreated, job)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
		writeTestJSON(w, http.StatusOK, map[string]any{})
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/diff"):
		writeTestJSON(w, http.StatusOK, map[string]any{
			"new_hosts": []map[string]any{{"ip_address": "10.5.0.7"}}, "gone_hosts": []any{}, "changed_hosts": []any{},
		})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/discovery/"):
		status := f.jobStatuses[0]
		if len(f.jobStatuses) > 1 {
			f.jobStatuses = f.jobStatuses[1:]
		}
		writeTestJSON(w, http.StatusOK, status)
	default:
		writeTestError(w, http.StatusNotFound, "no such route: "+key)
	}
}

func newFakeDiscoveryAPI(t *testing.T, networks ...apiNetwork) (*fakeDiscoveryAPI, *APIClient) {
	t.Helper()
	api := &fakeDiscoveryAPI{
		networks: networks, bodies: map[string]map[string]any{}, fail: map[string]int{}, exclusions: []string{},
		drop: map[string]bool{}, importAnswer: apiDiscoveryJob{Status: "completed", HostsFound: 2},
		jobStatuses: []apiDiscoveryJob{{Status: "running"}, {Status: "completed", HostsFound: 12}},
	}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, &APIClient{baseURL: server.URL, apiKey: "test-key", httpClient: server.Client(), userAgent: "test"}
}

func discoverOpts(o discoverOptions) *discoverOptions {
	if o.Method == "" {
		o.Method = "ping"
	}
	if o.TimeoutSeconds == 0 {
		o.TimeoutSeconds = 30
	}
	return &o
}

func TestDiscoverRun_CIDR(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out,
		discoverOpts(discoverOptions{CIDR: "10.5.0.0/24", Method: "tcp"}), time.Millisecond))

	assert.Equal(t, map[string]any{"networks": []any{"10.5.0.0/24"}, "method": "tcp"},
		api.bodies["POST /discovery"], "the CLI and the API use the same method names")
	assert.Contains(t, api.calls, "POST /discovery/job-1/start")
	got := out.String()
	assert.Contains(t, got, "Discovery of 10.5.0.0/24 completed: 12 host(s) found")
	assert.Contains(t, got, "1 new, 0 gone, 0 changed")
	assert.Contains(t, got, "new: 10.5.0.7")
	assert.Contains(t, got, "Discovery complete!")
}

func TestDiscoverRun_ConfiguredNetworkUsesItsOwnEndpoint(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))

	var out bytes.Buffer
	opts := discoverOpts(discoverOptions{NetworkName: "office", Method: "arp", MethodSet: true})
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	assert.Contains(t, api.calls, "POST /networks/net-1/discover")
	assert.NotContains(t, api.calls, "POST /discovery", "a configured network is not discovered as a bare CIDR")
	assert.Contains(t, out.String(), "--method is ignored for the configured network 'office'")
}

func TestDiscoverRun_AllConfiguredNetworks(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t,
		testNetwork("net-1", "office", "192.168.1.0/24", true),
		testNetwork("net-2", "lab", "10.9.0.0/16", false),
		testNetwork("net-3", "dmz", "172.16.0.0/24", true))
	api.jobStatuses = []apiDiscoveryJob{{Status: "completed", HostsFound: 3}}

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out,
		discoverOpts(discoverOptions{Configured: true}), time.Millisecond))

	assert.Contains(t, api.calls, "POST /networks/net-1/discover")
	assert.Contains(t, api.calls, "POST /networks/net-3/discover")
	assert.NotContains(t, api.calls, "POST /networks/net-2/discover", "a disabled network is left alone")
	assert.Contains(t, out.String(), "=== Discovering Network 2/2: 172.16.0.0/24 ===")
}

func TestDiscoverRun_AddRegistersTheNetworkFirst(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)

	var out bytes.Buffer
	opts := discoverOpts(discoverOptions{CIDR: "10.5.0.9/24", Add: true, AddName: "new", Method: "arp"})
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	assert.Equal(t, map[string]any{
		"name": "new", "cidr": "10.5.0.0/24", "discovery_method": "arp", "is_active": true,
	}, api.bodies["POST /networks"], "host bits are dropped and the method is kept")
	assert.Contains(t, api.calls, "POST /networks/net-new/discover")
	assert.Contains(t, out.String(), "Added network 'new' (10.5.0.0/24)")
}

func TestDiscoverRun_AddReusesAnExistingNetwork(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))
	api.fail["POST /networks"] = http.StatusConflict

	var out bytes.Buffer
	opts := discoverOpts(discoverOptions{CIDR: "192.168.1.0/24", Add: true})
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	assert.Contains(t, out.String(), "Network 'office' (192.168.1.0/24) is already configured")
	assert.Contains(t, api.calls, "POST /networks/net-1/discover")
}

// A name that belongs to a different network must not redirect the discovery.
func TestDiscoverRun_AddRefusesANameTakenByAnotherNetwork(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))
	api.fail["POST /networks"] = http.StatusConflict

	var out bytes.Buffer
	opts := discoverOpts(discoverOptions{CIDR: "10.0.0.0/24", Add: true, AddName: "office"})
	err := discoverRun(client, &out, &out, opts, time.Millisecond)
	require.Error(t, err)
	assert.Equal(t, "the name 'office' is taken by network 192.168.1.0/24; choose another with --name", err.Error())
	assert.NotContains(t, api.calls, "POST /networks/net-1/discover")
}

// The server's network column rejects host bits, so the CLI sends the
// network address: 192.168.1.37/24 is the network 192.168.1.0/24.
func TestDiscoveryCIDR(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.37/24": "192.168.1.0/24",
		"10.5.0.0/24":     "10.5.0.0/24",
		"10.5.0.9":        "10.5.0.9/32",
		"172.16.0.0/16":   "172.16.0.0/16",
	} {
		got, err := discoveryCIDR(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	_, err := discoveryCIDR("10.0.0.0/8")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too large to discover: the limit is /16")

	_, err = discoveryCIDR("not-a-network")
	require.Error(t, err)
}

func TestDiscoverRun_SendsTheNetworkAddress(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out, discoverOpts(discoverOptions{CIDR: "10.5.0.37/24"}),
		time.Millisecond))
	assert.Equal(t, []any{"10.5.0.0/24"}, api.bodies["POST /discovery"]["networks"])
}

func TestDiscoverRun_StartFailureNamesTheJob(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.fail["POST /discovery/job-1/start"] = http.StatusServiceUnavailable

	var out, errOut bytes.Buffer
	err := discoverRun(client, &out, &errOut, discoverOpts(discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, errOut.String(), "discovery job job-1 was created but could not be started")
}

func TestDiscoverRun_Errors(t *testing.T) {
	t.Run("no network given", func(t *testing.T) {
		_, client := newFakeDiscoveryAPI(t)
		var out bytes.Buffer
		err := discoverRun(client, &out, &out, discoverOpts(discoverOptions{}), time.Millisecond)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "a network is required")
	})

	t.Run("no configured networks", func(t *testing.T) {
		_, client := newFakeDiscoveryAPI(t)
		var out bytes.Buffer
		err := discoverRun(client, &out, &out, discoverOpts(discoverOptions{Configured: true}), time.Millisecond)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no active configured networks")
	})

	t.Run("job fails", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t)
		// The real API reports a failed job without a reason.
		api.jobStatuses = []apiDiscoveryJob{{Status: "failed"}}
		var out, errOut bytes.Buffer
		err := discoverRun(client, &out, &errOut, discoverOpts(discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)
		require.Error(t, err)
		assert.Equal(t, "discovery failed for 1 of 1 network(s)", err.Error())
		assert.Contains(t, errOut.String(), "job job-1 failed; the server log has the reason")
		assert.NotContains(t, out.String(), "Discovery complete!")
	})

	t.Run("server rejects the job", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t)
		api.fail["POST /discovery"] = http.StatusBadRequest
		var out, errOut bytes.Buffer
		err := discoverRun(client, &out, &errOut, discoverOpts(discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)
		require.Error(t, err)
		assert.Contains(t, errOut.String(), "discovery of 10.5.0.0/24 failed")
	})

	t.Run("one network failing does not stop the next", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t,
			testNetwork("net-1", "office", "192.168.1.0/24", true), testNetwork("net-3", "dmz", "172.16.0.0/24", true))
		api.fail["POST /networks/net-1/discover"] = http.StatusConflict
		api.jobStatuses = []apiDiscoveryJob{{Status: "completed", HostsFound: 2}}
		var out bytes.Buffer
		err := discoverRun(client, &out, &out, discoverOpts(discoverOptions{Configured: true}), time.Millisecond)
		require.Error(t, err)
		assert.Equal(t, "discovery failed for 1 of 2 network(s)", err.Error())
		assert.Contains(t, out.String(), "Discovery of 172.16.0.0/24 completed: 2 host(s) found")
	})
}

func TestWaitForDiscovery_GivesUpAfterTimeout(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.jobStatuses = []apiDiscoveryJob{{Status: "running"}}

	_, err := waitForDiscovery(client, "job-1", scanWait{interval: time.Millisecond, timeout: 5 * time.Millisecond})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "job job-1 is still running")
	assert.Contains(t, err.Error(), "keeps running on the server")
}
