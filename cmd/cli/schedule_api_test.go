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

// fakeSchedulesAPI serves the endpoints the schedule commands call.
type fakeSchedulesAPI struct {
	schedules []apiSchedule
	networks  []apiNetwork
	posted    map[string]any
	deleted   []string
	postFail  int
}

func (f *fakeSchedulesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	onePage := map[string]any{"total_pages": 1}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/schedules":
		writeTestJSON(w, http.StatusOK, map[string]any{"data": f.schedules, "pagination": onePage})
	case r.Method == http.MethodGet && r.URL.Path == "/networks":
		writeTestJSON(w, http.StatusOK, map[string]any{"data": f.networks, "pagination": onePage})
	case r.Method == http.MethodGet && r.URL.Path == "/profiles/linux-server":
		writeTestJSON(w, http.StatusOK, apiProfile{ID: "linux-server", Name: "Linux Server"})
	case r.Method == http.MethodGet && r.URL.Path == "/profiles":
		writeTestJSON(w, http.StatusOK, map[string]any{
			"data": []apiProfile{{ID: "linux-server", Name: "Linux Server"}}, "pagination": onePage,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/schedules":
		if f.postFail != 0 {
			writeTestError(w, f.postFail, "a schedule with that name already exists")
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&f.posted)
		writeTestJSON(w, http.StatusCreated, map[string]any{"id": "new"})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/schedules/"):
		f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/schedules/"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/schedules/s1/next-run":
		writeTestJSON(w, http.StatusOK, map[string]any{"schedule_id": "s1", "next_run": "2026-07-01T02:00:00Z"})
	default:
		writeTestError(w, http.StatusNotFound, "no such route")
	}
}

func newFakeSchedulesAPI(t *testing.T) (*fakeSchedulesAPI, *APIClient) {
	t.Helper()
	api := &fakeSchedulesAPI{networks: []apiNetwork{testNetwork("net-1", "office", "192.168.1.0/24", true)}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, &APIClient{baseURL: server.URL, apiKey: "test-key", httpClient: server.Client(), userAgent: "test"}
}

func TestFetchScheduledJobs(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)
	next := time.Date(2026, 7, 1, 2, 0, 0, 0, time.UTC)
	api.schedules = []apiSchedule{
		{
			ID: "s1", Name: "weekly-sweep", Type: "discovery", CronExpr: "0 2 * * 0",
			Enabled: true, NextRun: &next, NetworkID: "net-1", Method: "arp", DetectOS: true,
		},
		{ID: "s2", Name: "new-job", Type: "scan", CronExpr: "0 3 * * *"},
	}

	jobs, err := fetchScheduledJobs(client)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	assert.Equal(t, ScheduledJob{
		ID: "s1", Name: "weekly-sweep", JobType: "discovery", CronExpr: "0 2 * * 0",
		IsActive: true, NextRun: next,
		Config: map[string]interface{}{"network_id": "net-1", "method": "arp", "detect_os": true},
	}, jobs[0])
	assert.Empty(t, jobs[1].Config, "unset settings are left out")
	assert.False(t, jobs[1].NextRun.IsZero(), "without a server value the next run comes from the cron expression")
}

func TestFindScheduledJob(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)
	api.schedules = []apiSchedule{{ID: "s1", Name: "a"}, {ID: "s2", Name: "dup"}, {ID: "s3", Name: "dup"}}

	job, err := findScheduledJob(client, "a")
	require.NoError(t, err)
	assert.Equal(t, "s1", job.ID)

	_, err = findScheduledJob(client, "missing")
	require.Error(t, err)
	assert.Equal(t, "scheduled job 'missing' not found", err.Error())

	_, err = findScheduledJob(client, "dup")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 scheduled jobs are named 'dup'")
}

func TestScheduleAdd_Discovery(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)

	var out bytes.Buffer
	require.NoError(t, scheduleAdd(client, &out, &scheduleSpec{
		Name: "weekly-sweep", CronExpr: "0 2 * * 0", Type: scheduleTypeDiscovery,
		Network: "192.168.1.0/24", Method: "arp", DetectOS: true,
	}))

	assert.Equal(t, map[string]any{
		"name": "weekly-sweep", "cron_expr": "0 2 * * 0", "type": "discovery",
		"network_id": "net-1", "enabled": true, "method": "arp", "detect_os": true,
	}, api.posted, "the network is found by its CIDR and sent as an ID")
	got := out.String()
	assert.Contains(t, got, "Successfully created scheduled discovery job 'weekly-sweep'")
	assert.Contains(t, got, "Network: office (192.168.1.0/24)")
	assert.Contains(t, got, "Method: arp")
	assert.Contains(t, got, "OS Detection: ignored for discovery")
}

func TestScheduleAdd_Scan(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)

	var out bytes.Buffer
	require.NoError(t, scheduleAdd(client, &out, &scheduleSpec{
		Name: "daily-live", CronExpr: "0 */6 * * *", Type: scheduleTypeScan,
		Network: "office", LiveHosts: true, Profile: "linux-server", OSFamily: []string{"linux"},
	}))

	assert.Equal(t, map[string]any{
		"name": "daily-live", "cron_expr": "0 */6 * * *", "type": "scan",
		"network_id": "net-1", "enabled": true,
		"live_hosts_only": true, "profile_id": "linux-server", "os_family": []any{"linux"},
	}, api.posted)
	assert.Contains(t, out.String(), "Hosts: live hosts only")
	assert.Contains(t, out.String(), "Profile: linux-server")
}

func TestScheduleAdd_ResolvesTheNetworkAndProfile(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)
	api.networks = append(api.networks, testNetwork("net-2", "lab", "10.9.0.0/16", false))

	var out bytes.Buffer
	// A host address inside the CIDR names the same network; the profile is
	// given by name and sent by ID.
	require.NoError(t, scheduleAdd(client, &out, &scheduleSpec{
		Name: "x", CronExpr: "0 2 * * *", Type: scheduleTypeScan, Network: "192.168.1.5/24", Profile: "Linux Server",
	}))
	assert.Equal(t, "net-1", api.posted["network_id"])
	assert.Equal(t, "linux-server", api.posted["profile_id"])
	assert.NotContains(t, out.String(), "is disabled")

	out.Reset()
	require.NoError(t, scheduleAdd(client, &out, &scheduleSpec{
		Name: "y", CronExpr: "0 2 * * *", Type: scheduleTypeDiscovery, Network: "lab",
	}))
	assert.Contains(t, out.String(), "Warning: network 'lab' is disabled")

	api.posted = nil
	err := scheduleAdd(client, &out, &scheduleSpec{
		Name: "z", CronExpr: "0 2 * * *", Type: scheduleTypeScan, Network: "office", Profile: "no-such-profile",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "profile 'no-such-profile' not found")
	assert.Nil(t, api.posted, "a schedule with an unknown profile would scan nothing, so it is not created")
}

func TestScheduleAdd_Errors(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)
	var out bytes.Buffer

	err := scheduleAdd(client, &out, &scheduleSpec{Name: "x", CronExpr: "0 2 * * *", Type: scheduleTypeScan})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a network is required")

	err = scheduleAdd(client, &out, &scheduleSpec{
		Name: "x", CronExpr: "0 2 * * *", Type: scheduleTypeScan, Network: "10.9.0.0/16",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "network '10.9.0.0/16' is not registered")
	assert.Nil(t, api.posted, "nothing is created for an unknown network")

	api.postFail = http.StatusConflict
	err = scheduleAdd(client, &out, &scheduleSpec{
		Name: "x", CronExpr: "0 2 * * *", Type: scheduleTypeScan, Network: "office",
	})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
	assert.Equal(t, "a schedule with that name already exists", apiErr.Message)
	assert.NotContains(t, out.String(), "Successfully created")
}

func TestScheduleRemove(t *testing.T) {
	api, client := newFakeSchedulesAPI(t)
	api.schedules = []apiSchedule{{ID: "s1", Name: "weekly-sweep"}}

	var out bytes.Buffer
	require.NoError(t, scheduleRemove(client, &out, "weekly-sweep"))
	assert.Equal(t, []string{"s1"}, api.deleted)
	assert.Contains(t, out.String(), "Successfully removed scheduled job 'weekly-sweep'")

	err := scheduleRemove(client, &out, "missing")
	require.Error(t, err)
	assert.Len(t, api.deleted, 1, "nothing else is deleted")
}

func TestFetchServerNextRun(t *testing.T) {
	_, client := newFakeSchedulesAPI(t)

	next := fetchServerNextRun(client, "s1")
	require.NotNil(t, next)
	assert.Equal(t, time.Date(2026, 7, 1, 2, 0, 0, 0, time.UTC), *next)

	assert.Nil(t, fetchServerNextRun(client, "unknown"), "the caller keeps its own value when the server has none")
}

type handlerTransport struct{ api http.Handler }

func (s handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	s.api.ServeHTTP(w, req)
	return w.Result(), nil
}

func TestScheduleAddSupportsIPv6(t *testing.T) {
	const cidr = "2001:db8::/64"
	api := &fakeSchedulesAPI{networks: []apiNetwork{testNetwork("net-1", "test", cidr, true)}}
	client := &APIClient{baseURL: "https://server.example", httpClient: &http.Client{Transport: handlerTransport{api}}}
	spec := &scheduleSpec{Type: scheduleTypeScan, Network: "test"}
	require.NoError(t, scheduleAdd(client, &bytes.Buffer{}, spec))
	assert.NotNil(t, api.posted)
	spec.Type = scheduleTypeDiscovery
	require.NoError(t, scheduleAdd(client, &bytes.Buffer{}, spec))
	assert.NotNil(t, api.posted)
}

func TestProfileTestRejectsIPv6ZoneID(t *testing.T) {
	err := profilesTest(nil, &bytes.Buffer{}, "test", "fe80::1%eth0", true, scanWait{})
	require.ErrorContains(t, err, "IPv6 zone IDs")
}
