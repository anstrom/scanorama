// Package services — unit tests for WebhookService's delivery queue
// (Start, Publish, Close).
package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// recordingEndpoint is an httptest server that records the events posted to it.
type recordingEndpoint struct {
	*httptest.Server
	mu     sync.Mutex
	events []WebhookEvent
}

func newRecordingEndpoint(t *testing.T) *recordingEndpoint {
	t.Helper()
	e := &recordingEndpoint{}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var ev WebhookEvent
		assert.NoError(t, json.Unmarshal(body, &ev))
		e.mu.Lock()
		e.events = append(e.events, ev)
		e.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *recordingEndpoint) received() []WebhookEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]WebhookEvent(nil), e.events...)
}

// subscribedRepo answers ListWebhooksByEvent from endpoints' Events, as the
// database query does.
func subscribedRepo(endpoints ...*db.WebhookEndpoint) *mockWebhookRepo {
	return &mockWebhookRepo{
		listWebhooksByEventFn: func(_ context.Context, eventType string) ([]*db.WebhookEndpoint, error) {
			out := make([]*db.WebhookEndpoint, 0)
			for _, ep := range endpoints {
				for _, e := range ep.Events {
					if e == eventType {
						out = append(out, ep)
					}
				}
			}
			return out, nil
		},
	}
}

func closeWebhooks(t *testing.T, svc *WebhookService) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	svc.Close(ctx)
}

func TestWebhookService_Publish_DeliversToSubscribersOnly(t *testing.T) {
	subscribed := newRecordingEndpoint(t)
	other := newRecordingEndpoint(t)
	repo := subscribedRepo(
		&db.WebhookEndpoint{ID: uuid.New(), URL: subscribed.URL, Events: []string{EventScanCompleted}},
		&db.WebhookEndpoint{ID: uuid.New(), URL: other.URL, Events: []string{EventHostOnline}},
	)
	svc := NewWebhookService(repo, webhookDiscardLogger())
	svc.Start()

	svc.Publish(WebhookEvent{Type: EventScanCompleted, Payload: map[string]string{"scan_id": "s1"}})
	closeWebhooks(t, svc) // drains the queue

	got := subscribed.received()
	require.Len(t, got, 1)
	assert.Equal(t, EventScanCompleted, got[0].Type)
	assert.Equal(t, map[string]any{"scan_id": "s1"}, got[0].Payload)
	assert.Empty(t, other.received())
}

func TestWebhookService_Publish_DoesNotBlockWhenQueueFull(t *testing.T) {
	var lookups atomic.Int32
	repo := &mockWebhookRepo{
		listWebhooksByEventFn: func(context.Context, string) ([]*db.WebhookEndpoint, error) {
			lookups.Add(1)
			return make([]*db.WebhookEndpoint, 0), nil
		},
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())
	// Not started: nothing drains the queue, so the overflow must be dropped.
	done := make(chan struct{})
	go func() {
		for range webhookQueueSize + 10 {
			svc.Publish(WebhookEvent{Type: EventHostOffline})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a full queue")
	}

	svc.Start()
	closeWebhooks(t, svc)
	assert.Equal(t, int32(webhookQueueSize), lookups.Load(), "queued events delivered, overflow dropped")
}

func TestWebhookService_Publish_AfterCloseIsDropped(t *testing.T) {
	ep := newRecordingEndpoint(t)
	svc := NewWebhookService(
		subscribedRepo(&db.WebhookEndpoint{ID: uuid.New(), URL: ep.URL, Events: []string{EventHostOnline}}),
		webhookDiscardLogger())
	svc.Start()
	closeWebhooks(t, svc)
	closeWebhooks(t, svc) // a second Close is harmless

	svc.Publish(WebhookEvent{Type: EventHostOnline}) // must not panic on the closed queue
	svc.Start()                                      // nor restart the workers
	assert.Empty(t, ep.received())
}

func TestWebhookService_Close_AbortsHungDeliveryAtDeadline(t *testing.T) {
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hung.Close()
	defer close(release)

	var logged db.WebhookDeliveryLog
	logWritten := make(chan struct{})
	repo := subscribedRepo(&db.WebhookEndpoint{ID: uuid.New(), URL: hung.URL, Events: []string{EventScanStarted}})
	repo.createDeliveryLogFn = func(_ context.Context, log db.WebhookDeliveryLog) error {
		logged = log
		close(logWritten)
		return nil
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())
	svc.Start()
	svc.Publish(WebhookEvent{Type: EventScanStarted})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	svc.Close(ctx)

	assert.Less(t, time.Since(start), webhookClientTimeout/2, "Close returns soon after its deadline")
	<-logWritten
	assert.Equal(t, 1, logged.AttemptCount, "no retries once shutdown cancelled the delivery")
	assert.Nil(t, logged.DeliveredAt)
	require.NotNil(t, logged.LastError)
}

func TestWebhookService_Publish_RecordsAttemptsAndLastStatus(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()

	var logged db.WebhookDeliveryLog
	repo := subscribedRepo(&db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL, Events: []string{EventHostOffline}})
	repo.createDeliveryLogFn = func(_ context.Context, log db.WebhookDeliveryLog) error {
		logged = log
		return nil
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())
	delays := recordBackoff(svc)
	svc.Start()
	svc.Publish(WebhookEvent{Type: EventHostOffline})
	closeWebhooks(t, svc)

	assert.Equal(t, int32(webhookMaxRetries), hits.Load())
	assert.Len(t, delays(), webhookMaxRetries-1, "a wait between each pair of attempts")
	assert.Equal(t, webhookMaxRetries, logged.AttemptCount)
	require.NotNil(t, logged.StatusCode)
	assert.Equal(t, http.StatusServiceUnavailable, *logged.StatusCode)
	assert.Nil(t, logged.DeliveredAt)
}

func TestWebhookService_Publish_SignsEachEndpointDelivery(t *testing.T) {
	var sigs sync.Map
	makeServer := func(name string) *httptest.Server {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			sigs.Store(name, r.Header.Get(webhookSigHeader) == webhookSigPrefix+computeHMAC(name, body))
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(ts.Close)
		return ts
	}
	ts1, ts2 := makeServer("sec1"), makeServer("sec2")
	svc := NewWebhookService(subscribedRepo(
		&db.WebhookEndpoint{ID: uuid.New(), URL: ts1.URL, Secret: "sec1", Events: []string{EventHostOnline}},
		&db.WebhookEndpoint{ID: uuid.New(), URL: ts2.URL, Secret: "sec2", Events: []string{EventHostOnline}},
	), webhookDiscardLogger())
	svc.Start()
	svc.Publish(WebhookEvent{Type: EventHostOnline, Payload: map[string]string{"host": "10.0.0.1"}})
	closeWebhooks(t, svc)

	for _, name := range []string{"sec1", "sec2"} {
		ok, delivered := sigs.Load(name)
		require.True(t, delivered, "endpoint %s receives the event", name)
		assert.Equal(t, true, ok, "endpoint %s gets a body signed with its own secret", name)
	}
}

func TestWebhookService_Publish_SubscriberLookupErrorDeliversNothing(t *testing.T) {
	var logs atomic.Int32
	repo := &mockWebhookRepo{
		listWebhooksByEventFn: func(context.Context, string) ([]*db.WebhookEndpoint, error) {
			return nil, errList
		},
		createDeliveryLogFn: func(context.Context, db.WebhookDeliveryLog) error {
			logs.Add(1)
			return nil
		},
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())
	svc.Start()
	svc.Publish(WebhookEvent{Type: EventHostOnline})
	svc.Publish(WebhookEvent{Type: EventHostOffline}) // the dispatcher keeps going
	closeWebhooks(t, svc)
	assert.Zero(t, logs.Load())
}

// A hung endpoint must not hold up deliveries to other endpoints.
func TestWebhookService_Publish_HungEndpointDoesNotBlockOthers(t *testing.T) {
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hung.Close()
	defer close(release)
	healthy := newRecordingEndpoint(t)

	svc := NewWebhookService(subscribedRepo(
		&db.WebhookEndpoint{ID: uuid.New(), URL: hung.URL, Events: []string{EventHostOffline}},
		&db.WebhookEndpoint{ID: uuid.New(), URL: healthy.URL, Events: []string{EventHostOffline}},
	), webhookDiscardLogger())
	svc.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		svc.Close(ctx) // aborts the hung delivery
	}()

	const events = 20
	for range events {
		svc.Publish(WebhookEvent{Type: EventHostOffline})
	}
	require.Eventually(t, func() bool { return len(healthy.received()) == events },
		2*time.Second, 10*time.Millisecond, "the healthy endpoint receives every event while the other hangs")
}

func TestWebhookService_Close_ReportsEventsDroppedBeforeStart(t *testing.T) {
	var buf safeBuffer
	svc := NewWebhookService(&mockWebhookRepo{}, slog.New(slog.NewTextHandler(&buf, nil)))
	svc.Publish(WebhookEvent{Type: EventHostOnline})
	svc.Publish(WebhookEvent{Type: EventHostOnline})
	closeWebhooks(t, svc) // never started

	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, "webhook deliveries dropped at shutdown"), out)
	assert.Contains(t, out, "count=2")
}

func TestWebhookService_NilReceiver(t *testing.T) {
	var svc *WebhookService
	assert.NotPanics(t, func() {
		svc.Start()
		svc.Publish(WebhookEvent{Type: EventHostOnline})
		svc.Close(context.Background())
	})
}

// safeBuffer is a bytes.Buffer safe for concurrent log writes.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestWebhookService_DroppedDeliveriesReportedPerInterval checks that drops
// for an endpoint with a full queue are summed into at most one warning per
// interval, and that Close reports the rest.
func TestWebhookService_DroppedDeliveriesReportedPerInterval(t *testing.T) {
	var buf safeBuffer
	svc := NewWebhookService(&mockWebhookRepo{}, slog.New(slog.NewTextHandler(&buf, nil)))
	clock := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	svc.delivery.now = func() time.Time { return clock }
	dead, other := uuid.New(), uuid.New()

	svc.noteDropped(dead) // first drop: reported at once
	for range 9 {
		svc.noteDropped(dead) // within the interval: counted
	}
	svc.noteDropped(other)
	assert.Equal(t, 2, strings.Count(buf.String(), "level=WARN"), buf.String())

	clock = clock.Add(webhookDropWarnInterval)
	svc.noteDropped(dead) // interval passed: the 9 counted plus this one
	assert.Contains(t, buf.String(), "endpoint_id="+dead.String()+" count=10")

	svc.noteDropped(dead)
	svc.noteDropped(dead)
	closeWebhooks(t, svc)
	out := buf.String()
	assert.Equal(t, 4, strings.Count(out, "webhook endpoint queue full"), out)
	assert.Contains(t, out, "endpoint_id="+dead.String()+" count=2", "Close reports the drops not yet reported")
}
