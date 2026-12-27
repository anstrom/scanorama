package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// webhookSubscriptions is an in-memory webhook repository: ListWebhooksByEvent
// returns the endpoints whose Events include the type, as the database does.
type webhookSubscriptions struct {
	endpoints []*db.WebhookEndpoint
}

func (r *webhookSubscriptions) ListWebhooksByEvent(_ context.Context, ev string) ([]*db.WebhookEndpoint, error) {
	out := make([]*db.WebhookEndpoint, 0)
	for _, ep := range r.endpoints {
		if slices.Contains(ep.Events, ev) {
			out = append(out, ep)
		}
	}
	return out, nil
}

func (r *webhookSubscriptions) CreateDeliveryLog(context.Context, db.WebhookDeliveryLog) error {
	return nil
}

func (r *webhookSubscriptions) ListWebhooks(context.Context) ([]*db.WebhookEndpoint, error) {
	return r.endpoints, nil
}

func (r *webhookSubscriptions) CreateWebhook(context.Context, db.CreateWebhookInput) (*db.WebhookEndpoint, error) {
	return nil, fmt.Errorf("not implemented")
}

func (r *webhookSubscriptions) GetWebhook(context.Context, uuid.UUID) (*db.WebhookEndpoint, error) {
	return nil, fmt.Errorf("not implemented")
}

func (r *webhookSubscriptions) UpdateWebhook(
	context.Context, uuid.UUID, db.UpdateWebhookInput,
) (*db.WebhookEndpoint, error) {
	return nil, fmt.Errorf("not implemented")
}

func (r *webhookSubscriptions) DeleteWebhook(context.Context, uuid.UUID) error {
	return fmt.Errorf("not implemented")
}

func (r *webhookSubscriptions) ListDeliveryLogs(
	context.Context, uuid.UUID, int,
) ([]*db.WebhookDeliveryLog, error) {
	return nil, fmt.Errorf("not implemented")
}

// webhookReceiver is an endpoint that records the JSON bodies posted to it.
type webhookReceiver struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newWebhookReceiver(t *testing.T) *webhookReceiver {
	t.Helper()
	rcv := &webhookReceiver{}
	rcv.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var body map[string]any
		assert.NoError(t, json.Unmarshal(raw, &body))
		rcv.mu.Lock()
		rcv.bodies = append(rcv.bodies, body)
		rcv.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rcv.Close)
	return rcv
}

func (r *webhookReceiver) received() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.bodies)
}

var allWebhookEvents = []string{
	services.EventHostOnline, services.EventHostOffline,
	services.EventScanStarted, services.EventScanCompleted, services.EventDiscoveryCompleted,
}

// TestActivityPublisher_WebhookEvents fires each subscribable event through
// the publisher into a real WebhookService and checks that the endpoint
// subscribed to it receives one delivery and an endpoint subscribed to
// every other event receives none.
func TestActivityPublisher_WebhookEvents(t *testing.T) {
	tests := []struct {
		event       string
		fire        func(t *testing.T, p *ActivityPublisher)
		wantPayload map[string]any
	}{
		{
			event: services.EventScanStarted,
			fire: func(_ *testing.T, p *ActivityPublisher) {
				p.JobStarted(newActivityScanJob(&scanning.ScanResult{}, nil))
			},
			wantPayload: map[string]any{
				"scan_id": activityScanID, "target": "10.0.0.0/24", "status": "running", "progress": 0.0,
			},
		},
		{
			event: services.EventScanCompleted,
			fire: func(_ *testing.T, p *ActivityPublisher) {
				p.JobFinished(newActivityScanJob(&scanning.ScanResult{
					Hosts: make([]scanning.Host, 2), Stats: scanning.HostStats{Up: 2},
				}, nil), nil)
			},
			wantPayload: map[string]any{
				"scan_id": activityScanID, "target": "10.0.0.0/24", "status": "completed",
				"progress": 100.0, "results_count": 2.0,
			},
		},
		{
			event: services.EventDiscoveryCompleted,
			fire: func(t *testing.T, p *ActivityPublisher) {
				store := mocks.NewMockDiscoveryStore(gomock.NewController(t))
				expectRunningRow(store)
				store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).Return(discoveryDiff(1, 0, 2), nil)
				p.JobFinished(newActivityDiscoveryJob(store, 7), nil)
			},
			wantPayload: map[string]any{
				"job_id": activityDiscID.String(), "network": "192.168.1.0/24", "status": "completed",
				"progress": 100.0, "hosts_found": 7.0, "new_hosts": 1.0, "changed_hosts": 2.0,
			},
		},
		{
			event: services.EventHostOnline,
			fire: func(_ *testing.T, p *ActivityPublisher) {
				p.PublishHostStatusChange(db.HostStatusChange{
					HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "down", NewStatus: "up",
					ChangedAt: activityBaseTS,
				})
			},
			wantPayload: map[string]any{
				"host_id": activityHostID, "ip_address": "192.168.1.9", "old_status": "down", "new_status": "up",
				"changed_at": activityBaseTS.Format(time.RFC3339),
			},
		},
		{
			event: services.EventHostOffline,
			fire: func(_ *testing.T, p *ActivityPublisher) {
				p.PublishHostStatusChange(db.HostStatusChange{
					HostID: activityHostID, IPAddress: "192.168.1.9", OldStatus: "up", NewStatus: "down",
					ChangedAt: activityBaseTS,
				})
			},
			wantPayload: map[string]any{
				"host_id": activityHostID, "ip_address": "192.168.1.9", "old_status": "up", "new_status": "down",
				"changed_at": activityBaseTS.Format(time.RFC3339),
			},
		},
	}

	covered := make([]string, 0, len(tests))
	for _, tc := range tests {
		covered = append(covered, tc.event)
		t.Run(tc.event, func(t *testing.T) {
			matching := newWebhookReceiver(t)
			others := newWebhookReceiver(t)
			otherEvents := slices.DeleteFunc(slices.Clone(allWebhookEvents),
				func(e string) bool { return e == tc.event })
			svc := services.NewWebhookService(&webhookSubscriptions{endpoints: []*db.WebhookEndpoint{
				{ID: uuid.New(), URL: matching.URL, Events: []string{tc.event}, Enabled: true},
				{ID: uuid.New(), URL: others.URL, Events: otherEvents, Enabled: true},
			}}, createTestLogger())
			svc.Start()

			p := newSyncPublisher(&recordingBroadcaster{}).WithWebhooks(svc)
			tc.fire(t, p)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			svc.Close(ctx) // delivers what was published

			got := matching.received()
			require.Len(t, got, 1, "the subscribed endpoint receives the event")
			assert.Equal(t, tc.event, got[0]["type"])
			assert.Equal(t, tc.wantPayload, got[0]["payload"])
			assert.NotEmpty(t, got[0]["fired_at"])
			assert.Empty(t, others.received(), "endpoints not subscribed to the event receive nothing")
		})
	}
	assert.ElementsMatch(t, covered, allWebhookEvents, "every subscribable event has a case")
	assert.Len(t, services.AllowedWebhookEvents, len(allWebhookEvents))
}

// recordingWebhooks captures what ActivityPublisher publishes.
type recordingWebhooks struct {
	events []services.WebhookEvent
}

func (r *recordingWebhooks) Publish(ev services.WebhookEvent) { r.events = append(r.events, ev) }

func (r *recordingWebhooks) types() []string {
	out := make([]string, 0, len(r.events))
	for _, ev := range r.events {
		out = append(out, ev.Type)
	}
	return out
}

func TestActivityPublisher_WebhookFailedJobs(t *testing.T) {
	ctrl := gomock.NewController(t) // no diff is read for a failed discovery
	w := &recordingWebhooks{}
	p := newSyncPublisher(&recordingBroadcaster{}).WithWebhooks(w)

	jobErr := fmt.Errorf("nmap exited with status 1")
	p.JobFinished(newActivityScanJob(nil, jobErr), jobErr)
	store := mocks.NewMockDiscoveryStore(ctrl)
	expectRunningRow(store)
	p.JobFinished(newActivityDiscoveryJob(store, 0), jobErr)

	require.Equal(t, []string{services.EventScanCompleted, services.EventDiscoveryCompleted}, w.types())
	assert.Equal(t, "failed", w.events[0].Payload.(*ScanUpdateMessage).Status)
	assert.Equal(t, "failed", w.events[1].Payload.(*DiscoveryUpdateMessage).Status)
}

func TestActivityPublisher_NoWebhookForQueuedOrSkippedScans(t *testing.T) {
	w := &recordingWebhooks{}
	p := newSyncPublisher(&recordingBroadcaster{}).WithWebhooks(w)

	p.ScanWaiting(activityScanID, "10.0.0.0/24")
	p.JobFinished(wrappedScanJob{newActivityScanJob(nil, nil)}, nil) // skipped by the dispatcher
	p.JobStarted(&otherJob{})

	assert.Empty(t, w.events)
}

func TestHostStatusWebhookEvent(t *testing.T) {
	tests := []struct {
		oldStatus, newStatus string
		want                 string // "" for no event
	}{
		{"down", "up", services.EventHostOnline},
		{"unknown", "up", services.EventHostOnline},
		{"gone", "up", services.EventHostOnline},
		{"", "up", services.EventHostOnline},
		{"up", "down", services.EventHostOffline},
		{"unknown", "down", services.EventHostOffline},
		{"up", "gone", services.EventHostOffline},
		{"down", "gone", ""}, // already offline
		{"gone", "down", ""},
		{"up", "unknown", ""},
		{"up", "up", ""},
	}
	for _, tc := range tests {
		t.Run(tc.oldStatus+"->"+tc.newStatus, func(t *testing.T) {
			w := &recordingWebhooks{}
			newSyncPublisher(&recordingBroadcaster{}).WithWebhooks(w).PublishHostStatusChange(db.HostStatusChange{
				HostID: activityHostID, OldStatus: tc.oldStatus, NewStatus: tc.newStatus, ChangedAt: activityBaseTS,
			})
			if tc.want == "" {
				assert.Empty(t, w.events)
				return
			}
			require.Len(t, w.events, 1)
			assert.Equal(t, tc.want, w.events[0].Type)
			assert.Equal(t, tc.newStatus, w.events[0].Payload.(*HostStatusMessage).NewStatus)
		})
	}
}

// fakeDiffs is a discoveryDiffReader returning a fixed diff.
type fakeDiffs struct{ diff *db.DiscoveryDiff }

func (fakeDiffs) GetDiscoveryJob(context.Context, uuid.UUID) (*db.DiscoveryJob, error) {
	// Still running, so the run's own outcome is announced.
	return &db.DiscoveryJob{Status: db.DiscoveryJobStatusRunning}, nil
}

func (f fakeDiffs) GetDiscoveryDiff(context.Context, uuid.UUID) (*db.DiscoveryDiff, error) {
	return f.diff, nil
}

func engineDiscoveryJob(status string, hosts int) *db.DiscoveryJob {
	_, ipnet, _ := net.ParseCIDR("192.168.1.0/24")
	return &db.DiscoveryJob{
		ID: activityDiscID, Network: db.NetworkAddr{IPNet: *ipnet}, Status: status, HostsDiscovered: hosts,
	}
}

// Scheduled discoveries run on the engine, outside the scan queue, and are
// reported through discovery.JobObserver like queue discoveries.
func TestActivityPublisher_EngineDiscoveryLifecycle(t *testing.T) {
	b := &recordingBroadcaster{}
	w := &recordingWebhooks{}
	p := newSyncPublisher(b).WithWebhooks(w).WithDiscoveries(fakeDiffs{discoveryDiff(3, 1, 0)})

	p.DiscoveryStarted(engineDiscoveryJob(db.DiscoveryJobStatusRunning, 0))
	p.DiscoveryFinished(engineDiscoveryJob(db.DiscoveryJobStatusCompleted, 9), nil)

	require.Len(t, b.discoveries, 2)
	assert.Equal(t, &DiscoveryUpdateMessage{
		JobID: activityDiscID.String(), Network: "192.168.1.0/24", Status: "running",
	}, b.discoveries[0])
	want := &DiscoveryUpdateMessage{
		JobID: activityDiscID.String(), Network: "192.168.1.0/24", Status: "completed", Progress: 100,
		HostsFound: 9, NewHosts: 3, GoneHosts: 1,
	}
	assert.Equal(t, want, b.discoveries[1])
	require.Equal(t, []string{services.EventDiscoveryCompleted}, w.types(), "only the end is a webhook event")
	assert.Equal(t, want, w.events[0].Payload)
}

func TestActivityPublisher_EngineDiscoveryFailed(t *testing.T) {
	b := &recordingBroadcaster{}
	w := &recordingWebhooks{}
	p := newSyncPublisher(b).WithWebhooks(w) // no diff reader: none is needed for a failure

	p.DiscoveryFinished(engineDiscoveryJob(db.DiscoveryJobStatusFailed, 0), fmt.Errorf("nmap exited with status 1"))
	p.DiscoveryFinished(engineDiscoveryJob(db.DiscoveryJobStatusFailed, 0), nil)

	require.Len(t, w.events, 2)
	for i, ev := range w.events {
		msg := ev.Payload.(*DiscoveryUpdateMessage)
		assert.Equal(t, services.EventDiscoveryCompleted, ev.Type)
		assert.Equal(t, "failed", msg.Status, "event %d", i)
		assert.NotEmpty(t, msg.Error, "event %d", i)
	}
	assert.Equal(t, "nmap exited with status 1", w.events[0].Payload.(*DiscoveryUpdateMessage).Error)
}

func TestActivityPublisher_EngineDiscoveryWithoutDiffReader(t *testing.T) {
	w := &recordingWebhooks{}
	newSyncPublisher(&recordingBroadcaster{}).WithWebhooks(w).
		DiscoveryFinished(engineDiscoveryJob(db.DiscoveryJobStatusCompleted, 4), nil)
	require.Len(t, w.events, 1)
	msg := w.events[0].Payload.(*DiscoveryUpdateMessage)
	assert.Equal(t, "completed", msg.Status)
	assert.Equal(t, 4, msg.HostsFound)
	assert.Zero(t, msg.NewHosts)
}
