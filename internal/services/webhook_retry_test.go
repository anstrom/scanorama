// Package services — unit tests for webhook delivery retries and backoff.
package services

import (
	"context"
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

// recordBackoff makes svc's retry waits return at once, without jitter, and
// returns a function reporting the waits asked for so far.
func recordBackoff(svc *WebhookService) func() []time.Duration {
	var (
		mu     sync.Mutex
		delays []time.Duration
	)
	svc.jitter = func(time.Duration) time.Duration { return 0 }
	svc.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		delays = append(delays, d)
		mu.Unlock()
		return ctx.Err()
	}
	return func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Duration(nil), delays...)
	}
}

// failingEndpoint answers 503 to its first failures requests and 204 after
// that; failures < 0 means it always fails.
func failingEndpoint(t *testing.T, failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := hits.Add(1)
		if failures < 0 || n <= failures {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(ts.Close)
	return ts, &hits
}

// deliveryLogRepo records the delivery logs written.
func deliveryLogRepo() (repo *mockWebhookRepo, logs func() []db.WebhookDeliveryLog) {
	var (
		mu       sync.Mutex
		recorded []db.WebhookDeliveryLog
	)
	repo = &mockWebhookRepo{createDeliveryLogFn: func(_ context.Context, log db.WebhookDeliveryLog) error {
		mu.Lock()
		recorded = append(recorded, log)
		mu.Unlock()
		return nil
	}}
	logs = func() []db.WebhookDeliveryLog {
		mu.Lock()
		defer mu.Unlock()
		return append([]db.WebhookDeliveryLog(nil), recorded...)
	}
	return repo, logs
}

func TestWebhookRetryDelay(t *testing.T) {
	noJitter := func(time.Duration) time.Duration { return 0 }
	maxJitter := func(n time.Duration) time.Duration { return n - 1 }

	tests := []struct {
		attempt  int
		min, max time.Duration
	}{
		{1, time.Second, 1500*time.Millisecond - 1},
		{2, 2 * time.Second, 3*time.Second - 1},
		{3, 4 * time.Second, 6*time.Second - 1},
		{4, webhookBackoffMax, webhookBackoffMax*3/2 - 1},
		{10, webhookBackoffMax, webhookBackoffMax*3/2 - 1},
		{80, webhookBackoffMax, webhookBackoffMax*3/2 - 1}, // no overflow
	}
	for _, tc := range tests {
		assert.Equal(t, tc.min, webhookRetryDelay(tc.attempt, noJitter), "attempt %d without jitter", tc.attempt)
		assert.Equal(t, tc.max, webhookRetryDelay(tc.attempt, maxJitter), "attempt %d with most jitter", tc.attempt)
	}
}

func TestRandomJitter(t *testing.T) {
	assert.Zero(t, randomJitter(0))
	for range 100 {
		j := randomJitter(time.Second)
		assert.GreaterOrEqual(t, j, time.Duration(0))
		assert.Less(t, j, time.Second)
	}
}

func TestSleepContext(t *testing.T) {
	require.NoError(t, sleepContext(context.Background(), time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	require.ErrorIs(t, sleepContext(ctx, time.Hour), context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
}

func TestWebhookService_DeliverToEndpoint_BacksOffBetweenAttempts(t *testing.T) {
	ts, hits := failingEndpoint(t, -1)
	repo, logs := deliveryLogRepo()
	var logBuf safeBuffer
	svc := NewWebhookService(repo, slog.New(slog.NewTextHandler(&logBuf, nil)))
	delays := recordBackoff(svc)

	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL}
	svc.deliverToEndpoint(context.Background(), ep, []byte(`{}`), EventScanCompleted)

	assert.Equal(t, int32(webhookMaxRetries), hits.Load())
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, delays())
	require.Len(t, logs(), 1)
	assert.Equal(t, webhookMaxRetries, logs()[0].AttemptCount)
	assert.Nil(t, logs()[0].DeliveredAt)

	out := logBuf.String()
	assert.Equal(t, 1, strings.Count(out, "level=WARN"), "one warning per failed delivery, got:\n%s", out)
	assert.Contains(t, out, `msg="webhook delivery failed"`)
	assert.Contains(t, out, "attempts=3")
	assert.NotContains(t, out, "webhook delivery attempt failed", "per-attempt failures log at debug")
}

func TestWebhookService_DeliverToEndpoint_SucceedsOnRetry(t *testing.T) {
	ts, hits := failingEndpoint(t, 1)
	repo, logs := deliveryLogRepo()
	var logBuf safeBuffer
	svc := NewWebhookService(repo, slog.New(slog.NewTextHandler(&logBuf, nil)))
	delays := recordBackoff(svc)

	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL}
	svc.deliverToEndpoint(context.Background(), ep, []byte(`{}`), EventScanCompleted)

	assert.Equal(t, int32(2), hits.Load())
	assert.Equal(t, []time.Duration{time.Second}, delays())
	require.Len(t, logs(), 1)
	logged := logs()[0]
	assert.Equal(t, 2, logged.AttemptCount)
	assert.NotNil(t, logged.DeliveredAt)
	assert.Nil(t, logged.LastError)
	require.NotNil(t, logged.StatusCode)
	assert.Equal(t, http.StatusNoContent, *logged.StatusCode)
	assert.NotContains(t, logBuf.String(), "level=WARN")
}

// TestWebhookService_DeliverToEndpoint_RecordsLastAttemptOutcome checks that
// the status code logged belongs to the attempt whose error is logged.
func TestWebhookService_DeliverToEndpoint_RecordsLastAttemptOutcome(t *testing.T) {
	var hits atomic.Int32
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) < webhookMaxRetries {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ts.CloseClientConnections() // the last attempt gets no HTTP response
	}))
	t.Cleanup(ts.Close)
	repo, logs := deliveryLogRepo()
	svc := NewWebhookService(repo, webhookDiscardLogger())
	recordBackoff(svc)

	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL}
	svc.deliverToEndpoint(context.Background(), ep, []byte(`{}`), EventScanCompleted)

	require.Len(t, logs(), 1)
	logged := logs()[0]
	assert.Equal(t, webhookMaxRetries, logged.AttemptCount)
	assert.Nil(t, logged.StatusCode, "the last attempt got no status code")
	require.NotNil(t, logged.LastError)
	assert.NotContains(t, *logged.LastError, "non-2xx response: 503")
}

func TestWebhookService_DeliverToEndpoint_StopsWhenCancelledDuringBackoff(t *testing.T) {
	ts, hits := failingEndpoint(t, -1)
	repo, logs := deliveryLogRepo()
	svc := NewWebhookService(repo, webhookDiscardLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var sleeps int
	svc.sleep = func(ctx context.Context, _ time.Duration) error {
		sleeps++
		cancel() // the service shuts down while the delivery waits to retry
		return ctx.Err()
	}

	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL}
	svc.deliverToEndpoint(ctx, ep, []byte(`{}`), EventScanCompleted)

	assert.Equal(t, int32(1), hits.Load(), "no attempt after shutdown")
	assert.Equal(t, 1, sleeps)
	require.Len(t, logs(), 1)
	assert.Equal(t, 1, logs()[0].AttemptCount)
	require.NotNil(t, logs()[0].LastError)
}

func TestWebhookService_DeliverToEndpoint_NoWaitPastDeadline(t *testing.T) {
	ts, hits := failingEndpoint(t, -1)
	repo, logs := deliveryLogRepo()
	svc := NewWebhookService(repo, webhookDiscardLogger())
	delays := recordBackoff(svc)

	// Time for the first wait but not for a useful attempt after it: give up
	// instead of sleeping.
	ctx, cancel := context.WithTimeout(context.Background(), webhookBackoffBase+webhookMinAttemptWindow/2)
	defer cancel()
	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL}
	svc.deliverToEndpoint(ctx, ep, []byte(`{}`), EventScanCompleted)

	assert.Equal(t, int32(1), hits.Load())
	assert.Empty(t, delays())
	require.Len(t, logs(), 1)
	assert.Equal(t, 1, logs()[0].AttemptCount)
}

// TestWebhookService_Close_InterruptsBackoff uses the real wait: Close at
// shutdown must not wait out a retry backoff once its deadline passes.
func TestWebhookService_Close_InterruptsBackoff(t *testing.T) {
	ts, hits := failingEndpoint(t, -1)
	logWritten := make(chan db.WebhookDeliveryLog, 1)
	repo := subscribedRepo(&db.WebhookEndpoint{ID: uuid.New(), URL: ts.URL, Events: []string{EventScanStarted}})
	repo.createDeliveryLogFn = func(_ context.Context, log db.WebhookDeliveryLog) error {
		logWritten <- log
		return nil
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())
	svc.jitter = func(time.Duration) time.Duration { return 0 }
	waiting := make(chan struct{})
	svc.sleep = func(ctx context.Context, d time.Duration) error {
		close(waiting) // only one wait: Close must interrupt it
		return sleepContext(ctx, d)
	}
	svc.Start()
	svc.Publish(WebhookEvent{Type: EventScanStarted})
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the delivery never started its backoff")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	svc.Close(ctx)

	assert.Less(t, time.Since(start), webhookBackoffBase, "Close does not wait out the backoff")
	logged := <-logWritten
	assert.Equal(t, 1, logged.AttemptCount)
	assert.Equal(t, int32(1), hits.Load())
}

// TestWebhookService_BackoffDelaysOnlyItsEndpoint checks that an endpoint
// waiting to retry holds up only its own queue.
func TestWebhookService_BackoffDelaysOnlyItsEndpoint(t *testing.T) {
	failing, _ := failingEndpoint(t, -1)
	healthy := newRecordingEndpoint(t)
	svc := NewWebhookService(subscribedRepo(
		&db.WebhookEndpoint{ID: uuid.New(), URL: failing.URL, Events: []string{EventHostOnline}},
		&db.WebhookEndpoint{ID: uuid.New(), URL: healthy.URL, Events: []string{EventHostOnline}},
	), webhookDiscardLogger())
	release := make(chan struct{})
	waiting := make(chan struct{}, webhookEndpointQueueSize)
	svc.sleep = func(ctx context.Context, _ time.Duration) error {
		waiting <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	svc.Start()

	for range 3 {
		svc.Publish(WebhookEvent{Type: EventHostOnline})
	}
	select {
	case <-waiting: // the failing endpoint is mid-backoff on its first delivery
	case <-time.After(5 * time.Second):
		t.Fatal("the failing endpoint never started its backoff")
	}
	require.Eventually(t, func() bool { return len(healthy.received()) == 3 }, 5*time.Second, time.Millisecond,
		"the healthy endpoint gets every event while the failing one waits to retry")

	close(release)
	closeWebhooks(t, svc)
}
