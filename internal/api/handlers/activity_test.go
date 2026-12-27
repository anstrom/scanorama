package handlers

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/scanning"
)

// The frontend's activity feed test replays this file, so a change to what
// the backend sends shows up as a diff there. Regenerate with:
//
//	go test ./internal/api/handlers -run TestActivityMessages_FrontendFixture -update-fixtures
var updateFixtures = flag.Bool("update-fixtures", false, "rewrite frontend test fixtures")

var activityFixturePath = filepath.Join(
	"..", "..", "..", "frontend", "src", "test", "fixtures", "activity-messages.json")

// recordingBroadcaster captures what ActivityPublisher broadcasts.
type recordingBroadcaster struct {
	scans       []*ScanUpdateMessage
	discoveries []*DiscoveryUpdateMessage
	hosts       []*HostStatusMessage
	err         error
}

func (b *recordingBroadcaster) BroadcastScanUpdate(u *ScanUpdateMessage) error {
	b.scans = append(b.scans, u)
	return b.err
}

func (b *recordingBroadcaster) BroadcastDiscoveryUpdate(u *DiscoveryUpdateMessage) error {
	b.discoveries = append(b.discoveries, u)
	return b.err
}

func (b *recordingBroadcaster) BroadcastHostStatusChange(c *HostStatusMessage) error {
	b.hosts = append(b.hosts, c)
	return b.err
}

// mockActivityStore is a function-field ActivityStore.
type mockActivityStore struct {
	listFn func(ctx context.Context, limit int) ([]db.ActivityEvent, error)
}

func (m *mockActivityStore) ListRecentActivity(ctx context.Context, limit int) ([]db.ActivityEvent, error) {
	return m.listFn(ctx, limit)
}

var (
	activityScanID = "0d5f6a3e-6f0e-4b8e-9a43-0c1c7f2d9b11"
	activityDiscID = uuid.MustParse("5b8f7c2a-2e4d-4f61-8a0b-7d9e3c1f4a22")
	activityHostID = "9c1e2d3f-4a5b-4c6d-8e7f-0a1b2c3d4e55"
	activityBaseTS = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
)

// newSyncPublisher returns a publisher that does its background work inline.
func newSyncPublisher(b activityBroadcaster) *ActivityPublisher {
	p := NewActivityPublisher(b, createTestLogger())
	p.spawn = func(f func()) { f() }
	return p
}

func newActivityScanJob(result *scanning.ScanResult, err error) *scanning.ScanJob {
	job := scanning.NewScanJob(activityScanID, &scanning.ScanConfig{Targets: []string{"10.0.0.0/24"}}, nil,
		func(context.Context, *scanning.ScanConfig, *db.DB) (*scanning.ScanResult, error) { return result, err },
		nil)
	_ = job.Execute(context.Background())
	return job
}

func newActivityDiscoveryJob(store DiscoveryStore, hostsFound int) *discoveryJob {
	return &discoveryJob{
		id: activityDiscID.String(), jobID: activityDiscID, network: "192.168.1.0/24",
		database: store, hostsFound: hostsFound, cancelCtx: context.Background(),
	}
}

// expectRunningRow makes the publisher read a row the run has not ended, so
// that it announces the run's own outcome.
func expectRunningRow(store *mocks.MockDiscoveryStore) {
	store.EXPECT().GetDiscoveryJob(gomock.Any(), activityDiscID).AnyTimes().Return(
		&db.DiscoveryJob{Status: db.DiscoveryJobStatusRunning}, nil)
}

func discoveryDiff(newHosts, goneHosts, changed int) *db.DiscoveryDiff {
	return &db.DiscoveryDiff{
		JobID:        activityDiscID,
		NewHosts:     make([]db.DiffHost, newHosts),
		GoneHosts:    make([]db.DiffHost, goneHosts),
		ChangedHosts: make([]db.DiffHost, changed),
	}
}

// ── ActivityPublisher ─────────────────────────────────────────────────────────

func TestActivityPublisher_ScanLifecycle(t *testing.T) {
	b := &recordingBroadcaster{}
	p := newSyncPublisher(b)

	ok := newActivityScanJob(&scanning.ScanResult{
		Hosts: make([]scanning.Host, 3), Stats: scanning.HostStats{Up: 3},
	}, nil)
	p.JobStarted(ok)
	p.JobFinished(ok, nil)
	failed := newActivityScanJob(nil, fmt.Errorf("nmap exited with status 1"))
	p.JobFinished(failed, fmt.Errorf("nmap exited with status 1"))

	require.Len(t, b.scans, 3)
	assert.Equal(t, &ScanUpdateMessage{ScanID: activityScanID, Target: "10.0.0.0/24", Status: "running"}, b.scans[0])
	assert.Equal(t, &ScanUpdateMessage{
		ScanID: activityScanID, Target: "10.0.0.0/24", Status: "completed", Progress: 100, ResultsCount: 3,
	}, b.scans[1])
	assert.Equal(t, &ScanUpdateMessage{
		ScanID: activityScanID, Target: "10.0.0.0/24", Status: "failed", Error: "nmap exited with status 1",
	}, b.scans[2])
	assert.Empty(t, b.discoveries)
}

func TestActivityPublisher_DiscoveryCompletedWithDiff(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).Return(discoveryDiff(2, 1, 4), nil)

	b := &recordingBroadcaster{}
	p := newSyncPublisher(b)
	job := newActivityDiscoveryJob(store, 12)
	p.JobStarted(job)
	p.JobFinished(job, nil)

	require.Len(t, b.discoveries, 2)
	assert.Equal(t, &DiscoveryUpdateMessage{
		JobID: activityDiscID.String(), Network: "192.168.1.0/24", Status: "running",
	}, b.discoveries[0])
	assert.Equal(t, &DiscoveryUpdateMessage{
		JobID: activityDiscID.String(), Network: "192.168.1.0/24", Status: "completed", Progress: 100,
		HostsFound: 12, NewHosts: 2, GoneHosts: 1, ChangedHosts: 4,
	}, b.discoveries[1])
	assert.Empty(t, b.scans)
}

func TestActivityPublisher_DiscoveryDiffErrorStillPublishes(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).Return(nil, fmt.Errorf("db down"))

	b := &recordingBroadcaster{}
	newSyncPublisher(b).JobFinished(newActivityDiscoveryJob(store, 5), nil)

	require.Len(t, b.discoveries, 1)
	assert.Equal(t, "completed", b.discoveries[0].Status)
	assert.Equal(t, 5, b.discoveries[0].HostsFound)
	assert.Zero(t, b.discoveries[0].NewHosts)
}

func TestActivityPublisher_DiscoveryFailed(t *testing.T) {
	ctrl := gomock.NewController(t) // no diff is read for a failed job
	b := &recordingBroadcaster{}
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	job := newActivityDiscoveryJob(store, 0)
	newSyncPublisher(b).JobFinished(job, fmt.Errorf("context canceled"))

	require.Len(t, b.discoveries, 1)
	assert.Equal(t, &DiscoveryUpdateMessage{
		JobID: activityDiscID.String(), Network: "192.168.1.0/24", Status: "failed", Error: "context canceled",
	}, b.discoveries[0])
}

// wrappedScanJob wraps a ScanJob the way the scan dispatcher's job does.
type wrappedScanJob struct {
	*scanning.ScanJob
}

func TestActivityPublisher_WrappedScanJob(t *testing.T) {
	b := &recordingBroadcaster{}
	p := newSyncPublisher(b)
	job := wrappedScanJob{newActivityScanJob(&scanning.ScanResult{
		Hosts: make([]scanning.Host, 2), Stats: scanning.HostStats{Up: 2},
	}, nil)}
	p.JobStarted(job)
	p.JobFinished(job, nil)

	require.Len(t, b.scans, 2, "jobs that wrap a ScanJob are reported too")
	assert.Equal(t, "running", b.scans[0].Status)
	assert.Equal(t, "completed", b.scans[1].Status)
	assert.Equal(t, 2, b.scans[1].ResultsCount)
}

// TestActivityPublisher_ScanCountsUpHosts verifies that the result count is
// the hosts found up, not every address nmap listed: an -Pn scan of an
// unused range lists each address but confirms none (#1275).
func TestActivityPublisher_ScanCountsUpHosts(t *testing.T) {
	b := &recordingBroadcaster{}
	res := &scanning.ScanResult{Hosts: make([]scanning.Host, 7), Stats: scanning.HostStats{Up: 0, Total: 7}}
	newSyncPublisher(b).JobFinished(wrappedScanJob{newActivityScanJob(res, nil)}, nil)

	require.Len(t, b.scans, 1)
	assert.Equal(t, 0, b.scans[0].ResultsCount)
}

func TestActivityPublisher_SkippedScanSendsNoFinish(t *testing.T) {
	b := &recordingBroadcaster{}
	// No error and no result: the dispatcher skipped a scan cancelled while waiting.
	newSyncPublisher(b).JobFinished(wrappedScanJob{newActivityScanJob(nil, nil)}, nil)
	assert.Empty(t, b.scans)
}

func TestActivityPublisher_ScanWaiting(t *testing.T) {
	b := &recordingBroadcaster{}
	newSyncPublisher(b).ScanWaiting(activityScanID, "10.0.0.0/24")
	require.Len(t, b.scans, 1)
	assert.Equal(t, &ScanUpdateMessage{ScanID: activityScanID, Target: "10.0.0.0/24", Status: "queued"}, b.scans[0])
}

func TestActivityPublisher_IgnoresOtherJobTypes(t *testing.T) {
	b := &recordingBroadcaster{}
	p := newSyncPublisher(b)
	var other scanning.Job = &otherJob{}
	p.JobStarted(other)
	p.JobFinished(other, nil)
	assert.Empty(t, b.scans)
	assert.Empty(t, b.discoveries)
}

type otherJob struct{}

func (*otherJob) ID() string                    { return "x" }
func (*otherJob) Type() string                  { return "other" }
func (*otherJob) Target() string                { return "" }
func (*otherJob) Execute(context.Context) error { return nil }

func TestActivityPublisher_DiscoveryFinishedOffWorker(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).Return(discoveryDiff(0, 0, 0), nil)

	b := &recordingBroadcaster{}
	p := NewActivityPublisher(b, createTestLogger())
	var deferred func()
	p.spawn = func(f func()) { deferred = f }

	p.JobFinished(newActivityDiscoveryJob(store, 1), nil)
	assert.Empty(t, b.discoveries, "the diff is not read on the worker goroutine")
	require.NotNil(t, deferred)
	deferred()
	require.Len(t, b.discoveries, 1)
}

func TestActivityPublisher_HostStatusChangeInUTC(t *testing.T) {
	b := &recordingBroadcaster{}
	cet := time.FixedZone("CET", 3600)
	newSyncPublisher(b).PublishHostStatusChange(db.HostStatusChange{
		HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "up", NewStatus: "down",
		ChangedAt: activityBaseTS.In(cet),
	})
	require.Len(t, b.hosts, 1)
	assert.Equal(t, time.UTC, b.hosts[0].ChangedAt.Location())
	assert.True(t, b.hosts[0].ChangedAt.Equal(activityBaseTS))
}

func TestActivityPublisher_HostStatusChange(t *testing.T) {
	b := &recordingBroadcaster{err: fmt.Errorf("broadcast channel full")} // logged, not fatal
	newSyncPublisher(b).PublishHostStatusChange(db.HostStatusChange{
		HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "up", NewStatus: "down", ChangedAt: activityBaseTS,
	})

	require.Len(t, b.hosts, 1)
	assert.Equal(t, &HostStatusMessage{
		HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "up", NewStatus: "down", ChangedAt: activityBaseTS,
	}, b.hosts[0])
}

// ── ActivityHandler ───────────────────────────────────────────────────────────

func serveActivity(t *testing.T, store ActivityStore, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/activity"+query, http.NoBody)
	w := httptest.NewRecorder()
	NewActivityHandler(store, createTestLogger()).ListActivity(w, req)
	return w
}

func TestActivityHandler_ListActivity_Success(t *testing.T) {
	var gotLimit int
	store := &mockActivityStore{listFn: func(_ context.Context, limit int) ([]db.ActivityEvent, error) {
		gotLimit = limit
		return []db.ActivityEvent{
			{Kind: db.ActivityKindScan, At: activityBaseTS, ID: activityScanID, Status: "failed",
				Target: "10.0.0.5", Error: "timeout"},
			{Kind: db.ActivityKindDiscovery, At: activityBaseTS, ID: activityDiscID.String(),
				Status: "completed", Target: "192.168.1.0/24", HostsFound: 4, NewHosts: 1, GoneHosts: 2},
			{Kind: db.ActivityKindHostStatus, At: activityBaseTS, ID: activityHostID,
				Target: "192.168.1.9", OldStatus: "down", NewStatus: "up"},
			{Kind: "unknown", At: activityBaseTS},
		}, nil
	}}

	w := serveActivity(t, store, "?limit=10")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 10, gotLimit)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	events, ok := raw["events"].([]any)
	require.True(t, ok, "events must be an array")
	require.Len(t, events, 3, "unknown kinds are skipped")

	scan := events[0].(map[string]any)
	assert.Equal(t, "scan_update", scan["type"])
	assert.Equal(t, "2026-12-14T12:00:00Z", scan["timestamp"])
	scanData := scan["data"].(map[string]any)
	assert.Equal(t, activityScanID, scanData["scan_id"])
	assert.Equal(t, "failed", scanData["status"])
	assert.Equal(t, "10.0.0.5", scanData["target"])
	assert.Equal(t, "timeout", scanData["error"])

	disc := events[1].(map[string]any)
	assert.Equal(t, "discovery_update", disc["type"])
	discData := disc["data"].(map[string]any)
	assert.Equal(t, "192.168.1.0/24", discData["network"])
	assert.InDelta(t, 1, discData["new_hosts"], 0)
	assert.InDelta(t, 2, discData["gone_hosts"], 0)

	host := events[2].(map[string]any)
	assert.Equal(t, "host_status_change", host["type"])
	hostData := host["data"].(map[string]any)
	assert.Equal(t, "192.168.1.9", hostData["ip_address"])
	assert.Equal(t, "up", hostData["new_status"])
	assert.Equal(t, "down", hostData["old_status"])
}

func TestActivityHandler_ListActivity_DefaultAndCappedLimit(t *testing.T) {
	var limits []int
	store := &mockActivityStore{listFn: func(_ context.Context, limit int) ([]db.ActivityEvent, error) {
		limits = append(limits, limit)
		return make([]db.ActivityEvent, 0), nil
	}}

	w := serveActivity(t, store, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"events":[]}`, w.Body.String(), "empty history is [] not null")

	require.Equal(t, http.StatusOK, serveActivity(t, store, "?limit=5000").Code)
	assert.Equal(t, []int{defaultActivityLimit, maxActivityLimit}, limits)
}

func TestActivityHandler_ListActivity_BadLimit(t *testing.T) {
	store := &mockActivityStore{listFn: func(context.Context, int) ([]db.ActivityEvent, error) {
		t.Fatal("store must not be called for bad input")
		return nil, nil
	}}
	for _, q := range []string{"?limit=abc", "?limit=0", "?limit=-3"} {
		assert.Equal(t, http.StatusBadRequest, serveActivity(t, store, q).Code, q)
	}
}

func TestActivityHandler_ListActivity_StoreError(t *testing.T) {
	store := &mockActivityStore{listFn: func(context.Context, int) ([]db.ActivityEvent, error) {
		return nil, fmt.Errorf("connection refused")
	}}
	w := serveActivity(t, store, "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "connection refused")
}

// ── Frontend contract ────────────────────────────────────────────────────────

// buildActivityFixture returns every activity message shape the backend
// sends, live and from history, with fixed timestamps.
func buildActivityFixture(t *testing.T) []WebSocketMessage {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).Return(discoveryDiff(2, 1, 0), nil)

	b := &recordingBroadcaster{}
	p := newSyncPublisher(b)
	scanOK := newActivityScanJob(&scanning.ScanResult{
		Hosts: make([]scanning.Host, 3), Stats: scanning.HostStats{Up: 3},
	}, nil)
	p.ScanWaiting(activityScanID, "10.0.0.0/24")
	p.JobStarted(scanOK)
	p.JobFinished(scanOK, nil)
	p.JobFinished(newActivityScanJob(nil, fmt.Errorf("nmap exited with status 1")),
		fmt.Errorf("nmap exited with status 1"))
	disc := newActivityDiscoveryJob(store, 12)
	p.JobStarted(disc)
	p.JobFinished(disc, nil)
	p.JobFinished(newActivityDiscoveryJob(store, 0), fmt.Errorf("context canceled"))
	p.PublishHostStatusChange(db.HostStatusChange{
		HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "up", NewStatus: "down",
		ChangedAt: activityBaseTS,
	})

	out := make([]WebSocketMessage, 0, len(b.scans)+len(b.discoveries)+len(b.hosts)+4)
	ts := activityBaseTS
	next := func() time.Time { ts = ts.Add(time.Minute); return ts }
	for _, s := range b.scans {
		out = append(out, WebSocketMessage{Type: wsTypeScanUpdate, Timestamp: next(), Data: s})
	}
	for _, d := range b.discoveries {
		out = append(out, WebSocketMessage{Type: wsTypeDiscoveryUpdate, Timestamp: next(), Data: d})
	}
	for _, h := range b.hosts {
		out = append(out, WebSocketMessage{Type: wsTypeHostStatusChange, Timestamp: h.ChangedAt, Data: h})
	}

	// History rows go through the GET /activity conversion.
	history := []db.ActivityEvent{
		{Kind: db.ActivityKindScan, At: next(), ID: "history-scan", Status: "completed", Target: "10.0.1.0/24"},
		{Kind: db.ActivityKindScan, At: next(), ID: "history-queued", Status: "queued", Target: "10.0.3.0/24"},
		{Kind: db.ActivityKindDiscovery, At: next(), ID: "history-discovery", Status: "completed",
			Target: "10.0.2.0/24", HostsFound: 3},
		{Kind: db.ActivityKindHostStatus, At: next(), ID: "history-host", Target: "10.0.2.7",
			OldStatus: "down", NewStatus: "up"},
	}
	for i := range history {
		msg, ok := activityEventToMessage(&history[i])
		require.True(t, ok)
		out = append(out, msg)
	}
	return out
}

// TestActivityMessages_FrontendFixture fails when the messages the backend
// sends differ from the fixture the frontend's activity feed test replays.
func TestActivityMessages_FrontendFixture(t *testing.T) {
	got, err := json.MarshalIndent(buildActivityFixture(t), "", "  ")
	require.NoError(t, err)
	got = append(got, '\n')

	if *updateFixtures {
		require.NoError(t, os.WriteFile(activityFixturePath, got, 0o600))
	}
	want, err := os.ReadFile(activityFixturePath)
	require.NoError(t, err, "run with -update-fixtures to create it")
	assert.Equal(t, string(want), string(got),
		"backend activity messages changed: rerun with -update-fixtures and update the frontend feed")
}

// ActivityEventData and ActivityEvent only describe the response for the API
// spec, so nothing but this test notices when a message type gains a field.
func TestActivityEventData_CoversEveryMessageField(t *testing.T) {
	jsonFields := func(typ reflect.Type) map[string]reflect.Type {
		out := make(map[string]reflect.Type)
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			ft := typ.Field(i).Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			out[name] = ft
		}
		return out
	}

	documented := jsonFields(reflect.TypeOf(ActivityEventData{}))
	for _, msg := range []any{ScanUpdateMessage{}, DiscoveryUpdateMessage{}, HostStatusMessage{}} {
		typ := reflect.TypeOf(msg)
		for name, ft := range jsonFields(typ) {
			got, ok := documented[name]
			if assert.Truef(t, ok, "%s field %q is missing from ActivityEventData", typ.Name(), name) {
				assert.Equalf(t, ft, got, "%s field %q has another type in ActivityEventData", typ.Name(), name)
			}
		}
	}

	assert.Equal(t, jsonFields(reflect.TypeOf(WebSocketMessage{}))["type"],
		jsonFields(reflect.TypeOf(ActivityEvent{}))["type"])
	envelope := jsonFields(reflect.TypeOf(ActivityEvent{}))
	for name := range jsonFields(reflect.TypeOf(WebSocketMessage{})) {
		assert.Containsf(t, envelope, name, "WebSocketMessage field %q is missing from ActivityEvent", name)
	}
}
