package cli

import (
	"bytes"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// newFakeScanAPI is the profiles fake (it serves /scans) plus GET /hosts.
func newFakeScanAPI(t *testing.T, hosts ...hostRecord) (*fakeProfilesAPI, *APIClient) {
	t.Helper()
	api, client := newFakeProfilesAPI(t)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "completed"}}
	api.overrides["GET /hosts"] = func(w http.ResponseWriter, r *http.Request) {
		matched := make([]hostRecord, 0)
		for i := range hosts {
			h := &hosts[i]
			if s := r.URL.Query().Get("status"); s == "" || h.Status == s {
				matched = append(matched, *h)
			}
		}
		writeTestJSON(w, http.StatusOK, map[string]any{"data": matched, "pagination": map[string]any{"total_pages": 1}})
	}
	return api, client
}

func TestScanRun_Targets(t *testing.T) {
	api, client := newFakeScanAPI(t)
	api.results = apiScanResults{TotalHosts: 2, OpenPorts: 1, Results: []apiScanResult{
		{HostIP: "192.168.1.10", Port: 22, Protocol: "tcp", State: "open", Service: "ssh"},
	}}

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"192.168.1.10", "192.168.1.11"}, Ports: "22,80", ScanType: "connect"}
	require.NoError(t, scanRun(client, &out, opts, fastScanWait))

	assert.Equal(t, map[string]any{
		"name": "CLI scan of 2 target(s)", "targets": []any{"192.168.1.10", "192.168.1.11"},
		"ports": "22,80", "scan_type": "connect",
	}, api.bodies["POST /scans"])
	assert.Contains(t, api.calls, "POST /scans/scan-1/start")
	got := out.String()
	assert.Contains(t, got, "Starting scan of 2 target(s)")
	assert.Contains(t, got, "Scan completed successfully!")
	assert.Contains(t, got, "Open ports found: 1")
	assert.Contains(t, got, "22/tcp")
}

func TestScanRun_ProfileDecidesPortsAndType(t *testing.T) {
	api, client := newFakeScanAPI(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.0.1"}, Profile: "linux-server"}
	require.NoError(t, scanRun(client, &out, opts, fastScanWait))

	body := api.bodies["POST /scans"]
	assert.Equal(t, "linux-server", body["profile_id"])
	assert.NotContains(t, body, "ports")
	assert.NotContains(t, body, "scan_type")
}

func TestScanRun_LiveHosts(t *testing.T) {
	linux := hostSeen("10.0.0.1", "up", time.Hour)
	linux.Identity.OS.Shown = &identity.Shown{Family: new("Linux")}
	ignored := hostSeen("10.0.0.2", "up", time.Hour)
	ignored.IsIgnored = true
	vacated := hostSeen("10.0.0.5", "up", time.Hour)
	vacated.IPVacated = true
	api, client := newFakeScanAPI(t, linux, ignored, vacated, hostSeen("10.0.0.3", "down", time.Hour),
		hostSeen("10.0.0.4", "up", time.Hour))

	var out bytes.Buffer
	require.NoError(t, scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait))
	assert.ElementsMatch(t, []any{"10.0.0.1", "10.0.0.4"}, api.bodies["POST /scans"]["targets"],
		"hosts that are down, ignored or no longer hold their address are not scanned")

	out.Reset()
	opts := &scanOptions{LiveHosts: true, OSFamily: "linux", ScanType: "connect"}
	require.NoError(t, scanRun(client, &out, opts, fastScanWait))
	assert.Equal(t, []any{"10.0.0.1"}, api.bodies["POST /scans"]["targets"])
	assert.Equal(t, map[string]any{linux.IP: linux.ID}, api.bodies["POST /scans"]["target_host_ids"])
}

func TestScanRun_NoLiveHosts(t *testing.T) {
	api, client := newFakeScanAPI(t, hostSeen("10.0.0.3", "down", time.Hour))

	var out bytes.Buffer
	require.NoError(t, scanRun(client, &out, &scanOptions{LiveHosts: true, OSFamily: "windows"}, fastScanWait))
	assert.Contains(t, out.String(), "No live hosts found with OS family 'windows'")
	assert.NotContains(t, api.calls, "POST /scans", "nothing to scan, so no scan is created")
}

func TestScanRun_TooManyTargets(t *testing.T) {
	api, client := newFakeScanAPI(t)

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{Targets: make([]string, maxScanTargets+1)}, fastScanWait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "101 targets is more than one scan accepts (100)")
	assert.NotContains(t, api.calls, "POST /scans")
}

func TestScanRun_ServerRejectsScan(t *testing.T) {
	api, client := newFakeScanAPI(t)
	api.overrides["POST /scans"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusBadRequest, "target 1: \"nope!\" is not a valid IP address")
	}

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{Targets: []string{"nope!"}, ScanType: "connect"}, fastScanWait)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
}

func TestScanRun_FailedScan(t *testing.T) {
	api, client := newFakeScanAPI(t)
	reason := "nmap exited with status 1"
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed", ErrorMessage: &reason}}

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{Targets: []string{"10.0.0.1"}, ScanType: "connect"}, fastScanWait)
	require.Error(t, err)
	assert.Equal(t, "scan scan-1 failed: nmap exited with status 1", err.Error())
}

func TestBuildScanOptions(t *testing.T) {
	reset := func() {
		scanTargets, scanLiveHosts, scanPorts, scanType = "", false, "22,80", scanTypeConnect
		scanProfile, scanTimeout, scanOSFamily = "", defaultScanTimeout, ""
	}
	t.Cleanup(reset)

	reset()
	_, err := buildScanOptions(false, false)
	require.Error(t, err, "targets or live hosts are required")

	reset()
	scanTargets = "192.168.1.10,192.168.1.11"
	opts, err := buildScanOptions(false, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"192.168.1.10", "192.168.1.11"}, opts.Targets)
	assert.Equal(t, "22,80", opts.Ports)
	assert.Equal(t, "connect", opts.ScanType)

	scanProfile = "linux-server"
	opts, err = buildScanOptions(false, false)
	require.NoError(t, err)
	assert.Empty(t, opts.Ports, "defaults are not sent with a profile")
	assert.Empty(t, opts.ScanType)

	opts, err = buildScanOptions(true, true)
	require.NoError(t, err)
	assert.Equal(t, "22,80", opts.Ports, "an explicit flag overrides the profile")
	assert.Equal(t, "connect", opts.ScanType)

	for _, target := range []string{"2001:db8::1", "[2001:db8::1]", "2001:db8::/64", "::ffff:192.0.2.1"} {
		reset()
		scanTargets = "192.0.2.1," + target
		_, err = buildScanOptions(false, false)
		require.ErrorContains(t, err, "IPv6 targets are not supported")
		require.ErrorContains(t, err, target)
		_, err = resolveScanTargets(nil, &bytes.Buffer{}, &scanOptions{Targets: []string{target}})
		require.ErrorContains(t, err, target)
		err = profilesTest(nil, &bytes.Buffer{}, "test", target, true, scanWait{})
		require.ErrorContains(t, err, target)
	}
	reset()
	scanTargets = "192.0.2.1,192.0.2.0/24,192.0.2.5-10,host.example"
	_, err = buildScanOptions(false, false)
	require.NoError(t, err)

	for _, bad := range []func(){
		func() { scanType = "stealth" },
		func() { scanPorts = "99999" },
		func() { scanTimeout = 0 },
	} {
		reset()
		scanTargets = "10.0.0.1"
		bad()
		_, err = buildScanOptions(false, false)
		require.Error(t, err)
	}
}

// liveHosts returns n hosts that are up.
func liveHosts(n int) []hostRecord {
	hosts := make([]hostRecord, n)
	for i := range hosts {
		hosts[i] = hostSeen("10.0."+strconv.Itoa(i/250)+"."+strconv.Itoa(i%250+1), "up", time.Hour)
	}
	return hosts
}

// batchScanAPI serves one scan per POST /scans, numbered in order, and records
// the request bodies. status is each scan's status; refuse, when set, answers
// a create request itself and returns true.
type batchScanAPI struct {
	bodies []map[string]any
	status map[string]string
	refuse func(w http.ResponseWriter, request int) bool
}

func newBatchScanAPI(t *testing.T, scans int, hosts []hostRecord) (*batchScanAPI, *fakeProfilesAPI, *APIClient) {
	t.Helper()
	api, client := newFakeScanAPI(t, hosts...)
	batch := &batchScanAPI{status: map[string]string{}}
	requests := 0
	api.overrides["POST /scans"] = func(w http.ResponseWriter, _ *http.Request) {
		requests++
		batch.bodies = append(batch.bodies, api.bodies["POST /scans"])
		if batch.refuse != nil && batch.refuse(w, requests) {
			return
		}
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan-" + strconv.Itoa(requests)})
	}
	for n := 1; n <= scans; n++ {
		id := "scan-" + strconv.Itoa(n)
		batch.status[id] = scanStatusCompleted
		api.overrides["POST /scans/"+id+"/start"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusAccepted, apiScan{ID: id})
		}
		api.overrides["GET /scans/"+id] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusOK, apiScan{ID: id, Status: batch.status[id]})
		}
		api.overrides["GET /scans/"+id+"/results"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusOK, apiScanResults{TotalHosts: 1, OpenPorts: 1, Results: []apiScanResult{
				{HostIP: "host-of-" + id, Port: 22, Protocol: "tcp", State: "open", Service: "ssh"},
			}})
		}
	}
	return batch, api, client
}

// batchTargets returns the targets of every create request, all together.
func (b *batchScanAPI) batchTargets(t *testing.T) []any {
	t.Helper()
	var all []any
	for _, body := range b.bodies {
		targets, ok := body["targets"].([]any)
		require.True(t, ok)
		assert.LessOrEqual(t, len(targets), maxScanTargets)
		all = append(all, targets...)
	}
	return all
}

func TestScanRun_SplitsManyLiveHosts(t *testing.T) {
	hosts := liveHosts(2*maxScanTargets + 1)
	batch, _, client := newBatchScanAPI(t, 3, hosts)

	var out bytes.Buffer
	require.NoError(t, scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait))

	require.Len(t, batch.bodies, 3)
	assert.Equal(t, "CLI scan of 100 target(s), part 1 of 3", batch.bodies[0]["name"])
	assert.Equal(t, "CLI scan of 1 target(s), part 3 of 3", batch.bodies[2]["name"])
	want := make([]any, len(hosts))
	for i := range hosts {
		want[i] = hosts[i].IP
	}
	assert.ElementsMatch(t, want, batch.batchTargets(t), "every host is scanned once")

	got := out.String()
	assert.Contains(t, got, "Starting scan of 201 target(s)")
	assert.Contains(t, got, "Scan completed successfully!")
	assert.Contains(t, got, "Hosts with results: 3")
	assert.Contains(t, got, "Open ports found: 3")
	assert.Contains(t, got, "host-of-scan-3")
}

func TestScanRun_SkipsAnExcludedBatch(t *testing.T) {
	refused := services.AllTargetsExcludedMessage
	batch, _, client := newBatchScanAPI(t, 2, liveHosts(maxScanTargets+1))
	batch.refuse = func(w http.ResponseWriter, request int) bool {
		if request == 1 {
			writeTestError(w, http.StatusBadRequest, refused)
		}
		return request == 1
	}

	var out bytes.Buffer
	require.NoError(t, scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait))
	assert.Contains(t, out.String(), "Skipped 100 host(s): all are covered by network exclusions")
	assert.Contains(t, out.String(), "host-of-scan-2")

	batch.refuse = func(w http.ResponseWriter, _ int) bool {
		writeTestError(w, http.StatusBadRequest, refused)
		return true
	}
	err := scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait)
	require.ErrorContains(t, err, refused, "nothing left to scan is an error, as with one batch")
}

func TestScanRun_OneFailedBatch(t *testing.T) {
	batch, _, client := newBatchScanAPI(t, 2, liveHosts(maxScanTargets+1))
	batch.status["scan-1"] = scanStatusFailed

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait)
	require.ErrorContains(t, err, "scan scan-1 failed")
	assert.Contains(t, out.String(), "1 of 2 scans completed")
	assert.Contains(t, out.String(), "host-of-scan-2")
}

func TestScanRun_LaterBatchFails(t *testing.T) {
	refuse := func(batch *batchScanAPI, _ *fakeProfilesAPI) {
		batch.refuse = func(w http.ResponseWriter, request int) bool {
			if request == 2 {
				writeTestError(w, http.StatusTooManyRequests, "rate limit exceeded")
			}
			return request == 2
		}
	}
	notStarted := func(_ *batchScanAPI, api *fakeProfilesAPI) {
		api.overrides["POST /scans/scan-2/start"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestError(w, http.StatusConflict, "scan is already running")
		}
	}
	for _, tc := range []struct {
		name string
		fail func(*batchScanAPI, *fakeProfilesAPI)
		want string
	}{
		{"creating it", refuse, "rate limit exceeded"},
		{"starting it", notStarted, "scan scan-2 was created but could not be started"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch, api, client := newBatchScanAPI(t, 2, liveHosts(maxScanTargets+1))
			tc.fail(batch, api)

			var out bytes.Buffer
			err := scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait)
			require.ErrorContains(t, err, tc.want)
			assert.Contains(t, out.String(), "Already started and still running on the server: scan-1\n")
			assert.NotContains(t, api.calls, "GET /scans/scan-1", "the command does not wait")
		})
	}
}

func TestScanRun_TimeoutWithSeveralScans(t *testing.T) {
	batch, _, client := newBatchScanAPI(t, 3, liveHosts(2*maxScanTargets+1))
	batch.status["scan-1"] = "pending"
	batch.status["scan-3"] = "running"
	wait := scanWait{interval: time.Millisecond, timeout: 5 * time.Millisecond}

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, wait)
	require.ErrorContains(t, err, "scan scan-1 is still pending")
	assert.ErrorContains(t, err, "scan scan-3 is still running")
	// scan-2 had finished, so its results are printed although the wait for
	// scan-1 used up the time.
	assert.Contains(t, out.String(), "1 of 3 scans completed")
	assert.Contains(t, out.String(), "host-of-scan-2")
}

func TestScanRun_StartFailureAndTimeout(t *testing.T) {
	api, client := newFakeScanAPI(t)
	api.overrides["POST /scans/scan-1/start"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusConflict, "scan is already running")
	}
	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.0.1"}, ScanType: "connect"}
	err := scanRun(client, &out, opts, fastScanWait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan scan-1 was created but could not be started")

	api, client = newFakeScanAPI(t)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "pending"}}
	wait := scanWait{interval: time.Millisecond, timeout: 5 * time.Millisecond}
	err = scanRun(client, &out, opts, wait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan scan-1 is still pending")
	assert.Contains(t, err.Error(), "keeps running on the server")
}

func TestScanRunRefusesMixedLiveHostsBeforeFirstBatch(t *testing.T) {
	hosts := make([]hostRecord, 0, maxScanTargets+1)
	for i := 1; i <= maxScanTargets; i++ {
		hosts = append(hosts, hostSeen("192.0.2."+strconv.Itoa(i), "up", time.Hour))
	}
	hosts = append(hosts, hostSeen("2001:db8::1", "up", time.Hour))
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/hosts", r.URL.Path)
		writeTestJSON(w, http.StatusOK, map[string]any{"data": hosts, "pagination": map[string]any{"total_pages": 1}})
	})
	client := &APIClient{baseURL: "https://server.example", httpClient: &http.Client{Transport: handlerTransport{api}}}
	opts := &scanOptions{LiveHosts: true}
	err := scanRun(client, &bytes.Buffer{}, opts, scanWait{})
	require.ErrorContains(t, err, "2001:db8::1")
	err = scanLocalRun(t.Context(), client, &bytes.Buffer{}, opts, localRun{})
	require.ErrorContains(t, err, "2001:db8::1")
}
