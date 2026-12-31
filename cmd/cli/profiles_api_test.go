package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProfilesAPI serves the endpoints the profiles commands call.
type fakeProfilesAPI struct {
	mu       sync.Mutex
	profiles []apiProfile
	// scanStatuses are returned by successive GET /scans/{id} calls; the last
	// one repeats.
	scanStatuses []apiScan
	results      apiScanResults
	calls        []string
	bodies       map[string]map[string]any
	// overrides replace the default handling of "METHOD /path".
	overrides map[string]http.HandlerFunc
}

func (f *fakeProfilesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, key)
	if r.Body != nil && r.Method == http.MethodPost {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			f.bodies[key] = body
		}
	}

	if h, ok := f.overrides[key]; ok {
		h(w, r)
		return
	}

	switch {
	case key == "GET /profiles":
		writeTestJSON(w, http.StatusOK, map[string]any{
			"data":       f.profiles,
			"pagination": map[string]any{"page": 1, "page_size": 100, "total_items": len(f.profiles), "total_pages": 1},
		})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/profiles/"):
		id := strings.TrimPrefix(r.URL.Path, "/profiles/")
		for i := range f.profiles {
			if f.profiles[i].ID == id {
				writeTestJSON(w, http.StatusOK, f.profiles[i])
				return
			}
		}
		writeTestError(w, http.StatusNotFound, "profile not found")
	case key == "POST /scans":
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan-1", Status: "pending"})
	case key == "POST /scans/scan-1/start":
		writeTestJSON(w, http.StatusAccepted, apiScan{ID: "scan-1", Status: "running"})
	case key == "GET /scans/scan-1":
		status := f.scanStatuses[0]
		if len(f.scanStatuses) > 1 {
			f.scanStatuses = f.scanStatuses[1:]
		}
		writeTestJSON(w, http.StatusOK, status)
	case key == "GET /scans/scan-1/results":
		writeTestJSON(w, http.StatusOK, f.results)
	default:
		writeTestError(w, http.StatusNotFound, "no such route: "+key)
	}
}

func newFakeProfilesAPI(t *testing.T, profiles ...apiProfile) (*fakeProfilesAPI, *APIClient) {
	t.Helper()
	api := &fakeProfilesAPI{
		profiles: append([]apiProfile{}, profiles...), results: apiScanResults{Results: []apiScanResult{}},
		bodies: map[string]map[string]any{}, overrides: map[string]http.HandlerFunc{},
	}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, &APIClient{baseURL: server.URL, apiKey: "test-key", httpClient: server.Client(), userAgent: "test"}
}

func testProfile() apiProfile {
	p := apiProfile{
		ID:               "linux-server",
		Name:             "Linux Server",
		Description:      "Common services on a Linux server, with a description long enough to truncate",
		ScanType:         "connect",
		Ports:            "22,80,443",
		OSFamily:         []string{"linux"},
		OSPattern:        []string{".*Ubuntu.*"},
		Priority:         80,
		Scripts:          []string{"ssh-hostkey"},
		BuiltIn:          true,
		ServiceDetection: true,
		CreatedAt:        time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC),
		UpdatedAt:        time.Date(2026, 1, 3, 15, 4, 5, 0, time.UTC),
	}
	p.Timing.Template = "normal"
	return p
}

var fastScanWait = scanWait{interval: time.Millisecond, timeout: time.Second}

func TestProfilesList(t *testing.T) {
	custom := apiProfile{ID: "custom", Name: "Custom", ScanType: "syn"}
	_, client := newFakeProfilesAPI(t, testProfile(), custom)

	var out bytes.Buffer
	require.NoError(t, profilesList(client, &out))

	got := out.String()
	assert.Contains(t, got, "Found 2 scan profile(s)")
	assert.Contains(t, got, "Linux Server")
	assert.Contains(t, got, "linux")
	assert.Contains(t, got, "Yes", "a built-in profile is marked")
	assert.Contains(t, got, "Any", "a profile without an OS family suits any host")
	assert.NotContains(t, got, "long enough to truncate", "long descriptions are cut")
	assert.Contains(t, got, "scanorama profiles show <name>")
}

func TestProfilesList_Empty(t *testing.T) {
	_, client := newFakeProfilesAPI(t)

	var out bytes.Buffer
	require.NoError(t, profilesList(client, &out))
	assert.Contains(t, out.String(), "No scan profiles found")
}

func TestProfilesOutputSecurity_KeepFieldsOnOneLine(t *testing.T) {
	nmap := useFakeNmap(t)
	const controls = "\x1b[\r\n\x00\a"
	p := testProfile()
	p.Name = "Løk" + controls + "Nord"
	p.Description = "Start" + controls + "end"
	p.ScanType, p.OSFamily = "sy\nn", []string{"Lin\tux"}
	p.Ports, p.Timing.Template = "22,\r80", "nor\x00mal"
	api, client := newFakeProfilesAPI(t, p)
	api.scanStatuses = []apiScan{{Status: "completed"}}
	api.results.Results = []apiScanResult{{
		HostIP: "host\n1", Port: 22, Protocol: "t\rcp", State: "op\aen", Service: "s\x00sh",
	}}

	var list, live bytes.Buffer
	require.NoError(t, profilesList(client, &list))
	require.NoError(t, profilesTest(client, &live, p.ID, "192.0.2.10", false, fastScanWait))
	assert.Empty(t, nmap.runs)
	for _, output := range []string{list.String(), live.String()} {
		assert.False(t, strings.ContainsAny(output, "\x1b\r\x00\a\t"))
	}
	const name = "Løk [    Nord"
	assert.Contains(t, list.String(), name+"        sy n         Lin ux          Start [    end")
	assert.Contains(t, live.String(), "Testing profile '"+name+"' against target '192.0.2.10'")
	assert.Contains(t, live.String(), "Scan type: sy n\n  Ports: 22, 80\n  Timing: nor mal")
	assert.Contains(t, live.String(), "host 1           22/t cp    op en      s sh")
	assert.Contains(t, live.String(), "Profile '"+name+"' test completed")
}

func TestProfilesOutputSecurity_PreservePrintableNames(t *testing.T) {
	useFakeNmap(t)
	for _, name := range []string{"Linux Server", "Büro Øst 東京"} {
		p := testProfile()
		p.Name = name
		api, client := newFakeProfilesAPI(t, p)
		api.scanStatuses = []apiScan{{Status: "completed"}}
		var list, live bytes.Buffer
		require.NoError(t, profilesList(client, &list))
		require.NoError(t, profilesTest(client, &live, p.ID, "192.0.2.10", false, fastScanWait))
		assert.Contains(t, list.String(), name)
		assert.Contains(t, live.String(), "Testing profile '"+name+"'")
		assert.Contains(t, live.String(), "Profile '"+name+"' test completed")
	}
}

func TestProfilesOutputSecurity_TruncateFormattedColumns(t *testing.T) {
	p := testProfile()
	p.OSFamily = []string{strings.Repeat("ø", 10) + "\u202eåmore"}
	p.Description = strings.Repeat("a", 35) + "\nβmore"
	_, client := newFakeProfilesAPI(t, p)
	var list bytes.Buffer
	require.NoError(t, profilesList(client, &list))
	assert.Contains(t, list.String(), strings.Repeat("ø", 10)+" å... "+strings.Repeat("a", 35)+" β... Yes")
}

func TestProfilesOutputSecurity_FormatErrors(t *testing.T) {
	useFakeNmap(t)
	p := testProfile()
	p.Name = "North\nWest"
	other := p
	other.ID = "other\rid"
	api, client := newFakeProfilesAPI(t, p, other)
	_, err := findProfile(client, "South\aWest")
	assert.EqualError(t, err, "profile 'South West' not found")
	_, err = findProfile(client, p.Name)
	assert.EqualError(t, err, "2 profiles are named 'North West'; use an ID: linux-server, other id")

	var out bytes.Buffer
	err = profilesTest(client, &out, p.ID, "192.0.2.x\nx", false, fastScanWait)
	assert.EqualError(t, err, "invalid target IP '192.0.2.x x': invalid IP octet: x x")
	reason := "bad\rport"
	api.scanStatuses = []apiScan{{Status: "failed", ErrorMessage: &reason}}
	err = profilesTest(client, &out, p.ID, "192.0.2.10", false, fastScanWait)
	assert.EqualError(t, err, "scan scan-1 failed: bad port")
}

func TestProfilesOutputSecurity_ScanIDAndStatus(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeProfilesAPI(t, testProfile())
	api.overrides["POST /scans"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan\n2"})
	}
	api.overrides["POST /scans/scan\n2/start"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusAccepted, apiScan{Status: "running"})
	}
	api.overrides["GET /scans/scan\n2"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, apiScan{Status: "in\nprogress"})
	}
	var out bytes.Buffer
	err := profilesTest(client, &out, "linux-server", "192.0.2.10", false, scanWait{})
	assert.Contains(t, out.String(), "Scan scan 2 started")
	assert.ErrorContains(t, err, "scan scan 2 is still in progress")

	api.overrides["POST /scans/scan\n2/start"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusConflict, "already\nrunning")
	}
	err = profilesTest(client, &out, "linux-server", "192.0.2.10", false, fastScanWait)
	require.Error(t, err)
	reported := printableProfileError(err)
	assert.ErrorContains(t, reported, "scan scan 2 was created but could not be started")
	var apiErr *APIError
	require.ErrorAs(t, reported, &apiErr)
	assert.Equal(t, "already running", apiErr.Message)
	assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
}

func TestProfilesOutputSecurity_APIErrorKeepsStatusHint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusForbidden, map[string]string{"message": "access\nrefused", "request_id": "a\tb"})
	}))
	t.Cleanup(server.Close)
	got := runCLI(t, t.TempDir(), server.URL, "profiles", "list")
	assert.NotZero(t, got.code)
	assert.Contains(t, got.stderr, "Insufficient permissions for list profiles: access refused\n")
	assert.Contains(t, got.stderr, "Your API key does not have the required permissions.")
	assert.Contains(t, got.stderr, "Request ID: a b\n")
}

func TestProfilesShow_ByIDAndByName(t *testing.T) {
	for _, arg := range []string{"linux-server", "Linux Server"} {
		t.Run(arg, func(t *testing.T) {
			_, client := newFakeProfilesAPI(t, testProfile())

			var out bytes.Buffer
			require.NoError(t, profilesShow(client, &out, arg))

			got := out.String()
			assert.Contains(t, got, "Profile: Linux Server")
			assert.Contains(t, got, "ID: linux-server")
			assert.Contains(t, got, "OS Family: linux")
			assert.Contains(t, got, "OS Patterns: .*Ubuntu.*")
			assert.Contains(t, got, "Timing: normal")
			assert.Contains(t, got, "Priority: 80")
			assert.Contains(t, got, "Built-in: true")
			assert.Contains(t, got, "Created: 2026-01-02 15:04:05")
			assert.Contains(t, got, "Scripts: ssh-hostkey")
			assert.Contains(t, got, "Service detection: true")
			assert.Contains(t, got, "OS detection: false")
			assert.Contains(t, got, "Specific ports: 3 ports specified")
		})
	}
}

func TestProfilesShow_NotFound(t *testing.T) {
	_, client := newFakeProfilesAPI(t, testProfile())

	var out bytes.Buffer
	err := profilesShow(client, &out, "nope")
	require.Error(t, err)
	assert.Equal(t, "profile 'nope' not found", err.Error())
}

func TestProfilesTest_DryRunDoesNotScan(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())

	var out bytes.Buffer
	require.NoError(t, profilesTest(client, &out, "linux-server", "192.168.1.50", true, fastScanWait))

	got := out.String()
	assert.Contains(t, got, "Test Configuration for Profile: Linux Server")
	assert.Contains(t, got, "Target: 192.168.1.50")
	assert.Contains(t, got, "Ports: 22,80,443")
	for _, call := range api.calls {
		assert.NotContains(t, call, "/scans", "a dry run must not create a scan")
	}
}

func TestProfilesTest_RunsScanOnServerAndPrintsResults(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "running"}, {ID: "scan-1", Status: "completed"}}
	api.results = apiScanResults{TotalHosts: 1, OpenPorts: 2, Results: []apiScanResult{
		{HostIP: "192.168.1.50", Port: 22, Protocol: "tcp", State: "open", Service: "ssh"},
		{HostIP: "192.168.1.50", Port: 443, Protocol: "tcp", State: "open", Service: "https"},
	}}

	var out bytes.Buffer
	require.NoError(t, profilesTest(client, &out, "linux-server", "192.168.1.50", false, fastScanWait))

	body := api.bodies["POST /scans"]
	require.NotNil(t, body, "the scan is created on the server")
	assert.Equal(t, "linux-server", body["profile_id"])
	assert.Equal(t, []any{"192.168.1.50"}, body["targets"])
	assert.Contains(t, api.calls, "POST /scans/scan-1/start")

	got := out.String()
	assert.Contains(t, got, "Hosts with results: 1")
	assert.Contains(t, got, "Open ports found: 2")
	assert.Contains(t, got, "22/tcp")
	assert.Contains(t, got, "https")
	assert.Contains(t, got, "Profile 'Linux Server' test completed")
}

func TestProfilesTest_FailedScanReportsReason(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	reason := "nmap: permission denied"
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed", ErrorMessage: &reason}}

	var out bytes.Buffer
	err := profilesTest(client, &out, "linux-server", "192.168.1.50", false, fastScanWait)
	require.Error(t, err)
	assert.Equal(t, "scan scan-1 failed: nmap: permission denied", err.Error())
}

func TestProfilesTest_GivesUpAfterTimeout(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "running"}}

	var out bytes.Buffer
	wait := scanWait{interval: time.Millisecond, timeout: 5 * time.Millisecond}
	err := profilesTest(client, &out, "linux-server", "192.168.1.50", false, wait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan scan-1 is still running")
}

func TestFetchProfiles_ServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "database unavailable")
	}))
	t.Cleanup(server.Close)
	client := &APIClient{baseURL: server.URL, apiKey: "k", httpClient: server.Client(), userAgent: "test"}

	_, err := fetchProfiles(client)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	assert.Equal(t, "database unavailable", apiErr.Message)
}

func TestDisplayPortList(t *testing.T) {
	cases := map[string]string{
		"80,443,8080":                "Ports: 80,443,8080",
		"1,2,3,4,5,6,7,8,9,10,11,12": "Ports: 1,2,3,4,5... (and 7 more)",
		"1-1024":                     "Port range: 1-1024",
		"T:100":                      "Top ports: T:100",
		"443":                        "Port specification: 443",
	}
	for ports, want := range cases {
		var out bytes.Buffer
		displayPortList(&out, ports)
		assert.Contains(t, out.String(), want, ports)
	}
}

func TestFetchProfiles_FollowsPagination(t *testing.T) {
	api, client := newFakeProfilesAPI(t)
	api.overrides["GET /profiles"] = func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		writeTestJSON(w, http.StatusOK, map[string]any{
			"data":       []apiProfile{{ID: "p" + page, Name: "Profile " + page}},
			"pagination": map[string]any{"total_pages": 3},
		})
	}

	profiles, err := fetchProfiles(client)
	require.NoError(t, err)
	require.Len(t, profiles, 3)
	assert.Equal(t, "p3", profiles[2].ID)
}

func TestFindProfile_AmbiguousNameListsIDs(t *testing.T) {
	_, client := newFakeProfilesAPI(t,
		apiProfile{ID: "a", Name: "Built-in Profile"}, apiProfile{ID: "b", Name: "Built-in Profile"})

	_, err := findProfile(client, "Built-in Profile")
	require.Error(t, err)
	assert.Equal(t, "2 profiles are named 'Built-in Profile'; use an ID: a, b", err.Error())
}

// "." and "x/stats" would reach other routes if sent as an ID.
func TestFindProfile_OddArgumentsAreOnlyNames(t *testing.T) {
	for _, arg := range []string{".", "..", "linux-server/stats"} {
		api, client := newFakeProfilesAPI(t, testProfile())

		_, err := findProfile(client, arg)
		require.Error(t, err, arg)
		assert.Contains(t, err.Error(), "not found")
		assert.Equal(t, []string{"GET /profiles"}, api.calls, "no lookup by ID for %q", arg)
	}
}

func TestFindProfile_ServerErrorIsNotTreatedAsMissing(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.overrides["GET /profiles/linux-server"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "database unavailable")
	}

	_, err := findProfile(client, "linux-server")
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	assert.Equal(t, []string{"GET /profiles/linux-server"}, api.calls, "must not fall back to the list")
}

func TestProfilesTest_CreateScanRejected(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.overrides["POST /scans"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusBadRequest, "invalid target")
	}

	var out bytes.Buffer
	err := profilesTest(client, &out, "linux-server", "192.168.1.50", false, fastScanWait)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "invalid target", apiErr.Message)
	assert.NotContains(t, api.calls, "POST /scans/scan-1/start")
}

func TestProfilesTest_StartFailureNamesTheScan(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.overrides["POST /scans/scan-1/start"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusConflict, "scan is already running")
	}

	var out bytes.Buffer
	err := profilesTest(client, &out, "linux-server", "192.168.1.50", false, fastScanWait)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan scan-1 was created but could not be started")
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr, "the API error stays reachable for the status hints")
	assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
}

func TestProfilesTest_FailedScanWithoutReason(t *testing.T) {
	api, client := newFakeProfilesAPI(t, testProfile())
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed"}}

	var out bytes.Buffer
	err := profilesTest(client, &out, "linux-server", "192.168.1.50", false, fastScanWait)
	require.Error(t, err)
	assert.Equal(t, "scan scan-1 failed: no reason given", err.Error())
}

func TestProfilesTest_ScanNameFitsTheServerLimit(t *testing.T) {
	long := testProfile()
	long.ID = strings.Repeat("x", 200)
	api, client := newFakeProfilesAPI(t, long)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "completed"}}

	var out bytes.Buffer
	require.NoError(t, profilesTest(client, &out, long.ID, "192.168.1.50", false, fastScanWait))
	name, _ := api.bodies["POST /scans"]["name"].(string)
	assert.LessOrEqual(t, len(name), maxScanNameLen)
	assert.True(t, strings.HasPrefix(name, "Profile test: "))
}

func TestFetchScanResults_ReadsEveryPage(t *testing.T) {
	api, client := newFakeProfilesAPI(t)
	api.overrides["GET /scans/scan-1/results"] = func(w http.ResponseWriter, r *http.Request) {
		rows := scanResultsPageSize
		if r.URL.Query().Get("page") == "2" {
			rows = 3
		}
		writeTestJSON(w, http.StatusOK, apiScanResults{
			TotalHosts: 1, OpenPorts: 103, Results: make([]apiScanResult, rows),
		})
	}

	results, err := fetchScanResults(client, "scan-1", time.Time{}, fastScanWait.interval)
	require.NoError(t, err)
	assert.Len(t, results.Results, scanResultsPageSize+3)
	assert.Equal(t, 103, results.OpenPorts)
}

func TestProfileCommandsPrintOnlyHarmlessIDs(t *testing.T) {
	for _, tc := range []struct{ id, arg string }{
		{"linux-server", "linux-server"},
		{"büro_2.lan", "büro_2.lan"},
		{"-evil", "<profile-id>"},
		{"web-(prod)", "<profile-id>"},
		{"bob's-hosts", "<profile-id>"},
		{"a;reboot", "<profile-id>"},
		{"two\nlines", "<profile-id>"},
		{"", "<profile-id>"},
	} {
		profile := testProfile()
		profile.ID = tc.id

		var show, dryRun bytes.Buffer
		displayProfileDetails(&show, &profile)
		displayTestConfiguration(&dryRun, &profile, "192.0.2.10")

		assert.Contains(t, show.String(), "scan --targets <host> --profile "+tc.arg+"\n")
		assert.Contains(t, show.String(), "profiles test "+tc.arg+" --target <host>\n")
		assert.Contains(t, dryRun.String(), "profiles test "+tc.arg+" --target 192.0.2.10\n")
	}
}

func TestProfileOutputHasNoControlCharacters(t *testing.T) {
	const hostile = "x\x1b[2K\r\n\u009b\u202e"
	profile := testProfile()
	profile.ID, profile.Name, profile.Description = hostile, hostile, hostile
	profile.ScanType, profile.Ports, profile.Timing.Template = hostile, hostile, hostile
	profile.OSFamily, profile.OSPattern, profile.Scripts = []string{hostile}, []string{hostile}, []string{hostile}
	profile.Options = map[string]string{hostile: hostile}

	var out bytes.Buffer
	displayProfileDetails(&out, &profile)
	displayTestConfiguration(&out, &profile, "192.0.2.10")

	for _, r := range []string{"\x1b", "\r", "\u009b", "\u202e"} {
		assert.NotContains(t, out.String(), r)
	}
	assert.NotContains(t, out.String(), "x [2K\n", "a newline in a field does not start a line")
}

func TestFetchScanResultsRequiresListAndCounts(t *testing.T) {
	for _, body := range []string{
		`{}`, `{"total_hosts":0,"open_ports":0}`, `{"results":[],"open_ports":0}`, `{"results":[],"total_hosts":0}`,
	} {
		api, client := newFakeProfilesAPI(t)
		api.overrides["GET /scans/scan-1/results"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestBody(w, http.StatusOK, body)
		}
		results, err := fetchScanResults(client, "scan-1", time.Time{}, fastScanWait.interval)
		require.ErrorContains(t, err, "failed to decode API response")
		assert.Nil(t, results)
	}
}
