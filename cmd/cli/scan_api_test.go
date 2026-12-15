package cli

import (
	"bytes"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newFakeScanAPI is the profiles fake (it serves /scans) plus GET /hosts.
func newFakeScanAPI(t *testing.T, hosts ...hostRecord) (*fakeProfilesAPI, *APIClient) {
	t.Helper()
	api, client := newFakeProfilesAPI(t)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "completed"}}
	api.overrides["GET /hosts"] = func(w http.ResponseWriter, r *http.Request) {
		matched := make([]hostRecord, 0)
		for _, h := range hosts {
			if s := r.URL.Query().Get("status"); s == "" || h.Status == s {
				matched = append(matched, h)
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
	linux.OSFamily = "Linux"
	ignored := hostSeen("10.0.0.2", "up", time.Hour)
	ignored.IsIgnored = true
	api, client := newFakeScanAPI(t, linux, ignored, hostSeen("10.0.0.3", "down", time.Hour),
		hostSeen("10.0.0.4", "up", time.Hour))

	var out bytes.Buffer
	require.NoError(t, scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait))
	assert.ElementsMatch(t, []any{"10.0.0.1", "10.0.0.4"}, api.bodies["POST /scans"]["targets"],
		"hosts that are down or ignored are not scanned")

	out.Reset()
	opts := &scanOptions{LiveHosts: true, OSFamily: "linux", ScanType: "connect"}
	require.NoError(t, scanRun(client, &out, opts, fastScanWait))
	assert.Equal(t, []any{"10.0.0.1"}, api.bodies["POST /scans"]["targets"])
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

func TestScanRun_TooManyLiveHosts(t *testing.T) {
	hosts := make([]hostRecord, maxScanTargets+1)
	for i := range hosts {
		hosts[i] = hostSeen("10.0."+strconv.Itoa(i/250)+"."+strconv.Itoa(i%250+1), "up", time.Hour)
	}
	api, client := newFakeScanAPI(t, hosts...)

	var out bytes.Buffer
	err := scanRun(client, &out, &scanOptions{LiveHosts: true, ScanType: "connect"}, fastScanWait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "101 targets is more than one scan accepts")
	assert.NotContains(t, api.calls, "POST /scans")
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
