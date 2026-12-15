// Package services — asynchronous delivery of webhook events.
//
// Publish puts an event on a bounded queue and returns at once. A single
// dispatcher goroutine takes each event, looks up the endpoints subscribed
// to it and hands one delivery per endpoint to that endpoint's own bounded
// queue. Every endpoint has one worker goroutine that delivers its queue in
// order, retrying with backoff. A slow, hung or failing endpoint therefore
// only delays (and, once its queue is full, drops) its own deliveries; other
// endpoints and the dispatcher keep going.
package services

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	// webhookQueueSize bounds the events waiting for the dispatcher; Publish
	// drops an event when the queue is full rather than block its caller.
	webhookQueueSize = 256
	// webhookEndpointQueueSize bounds the deliveries waiting for one endpoint.
	webhookEndpointQueueSize = 64
	// webhookDropWarnInterval is how often, at most, deliveries dropped for
	// one endpoint with a full queue are reported; drops in between are
	// counted and reported together.
	webhookDropWarnInterval = time.Minute
)

// webhookDelivery is WebhookService's delivery state.
type webhookDelivery struct {
	mu      sync.Mutex // guards started, closed and sends on events
	events  chan WebhookEvent
	started bool
	closed  bool

	// ctx is cancelled by Close once its drain deadline passes, aborting
	// deliveries in flight; queued ones are then counted in dropped.
	ctx     context.Context
	cancel  context.CancelFunc
	dropped atomic.Int64

	// endpoints is touched only by the dispatcher goroutine, and by Close
	// after the dispatcher has returned.
	endpoints map[uuid.UUID]chan endpointDelivery
	// drops counts, per endpoint, deliveries dropped because its queue was
	// full and not yet reported. Same access rule as endpoints.
	drops map[uuid.UUID]*endpointDrops
	// now is the clock for drop reports; tests replace it.
	now func() time.Time

	dispatchWG sync.WaitGroup
	endpointWG sync.WaitGroup
}

// endpointDrops is the unreported drop count of one endpoint.
type endpointDrops struct {
	count      int
	reportedAt time.Time
}

// endpointDelivery is one event waiting for one endpoint.
type endpointDelivery struct {
	ep        *db.WebhookEndpoint
	payload   []byte
	eventType string
}

func (d *webhookDelivery) init() {
	d.events = make(chan WebhookEvent, webhookQueueSize)
	d.ctx, d.cancel = context.WithCancel(context.Background())
	d.endpoints = make(map[uuid.UUID]chan endpointDelivery)
	d.drops = make(map[uuid.UUID]*endpointDrops)
	d.now = time.Now
}

// Start launches event delivery. Calling it again, or after Close, does
// nothing. Events published before Start wait in the queue.
func (s *WebhookService) Start() {
	if s == nil {
		return
	}
	d := &s.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started || d.closed {
		return
	}
	d.started = true
	d.dispatchWG.Add(1)
	go s.dispatch()
}

// Publish queues event for delivery to its subscribers and returns at once:
// event sources such as the scan queue must never wait on a webhook
// endpoint. When the queue is full the event is dropped with a warning; once
// the service is closed (at shutdown) events are dropped with a debug log.
func (s *WebhookService) Publish(event WebhookEvent) {
	if s == nil {
		return
	}
	d := &s.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		s.logger.Debug("webhook service closed, event dropped", "event", event.Type)
		return
	}
	select {
	case d.events <- event:
	default:
		s.logger.Warn("webhook queue full, event dropped", "event", event.Type)
	}
}

// Close stops accepting events and waits for what is queued to be
// delivered. When ctx ends first, deliveries in flight are aborted and the
// rest are dropped, reported in one warning; Close still waits for every
// delivery goroutine to return.
func (s *WebhookService) Close(ctx context.Context) {
	if s == nil {
		return
	}
	d := &s.delivery
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	started := d.started
	close(d.events)
	d.mu.Unlock()

	if !started {
		d.dropped.Add(int64(len(d.events)))
	}
	done := make(chan struct{})
	go func() {
		d.dispatchWG.Wait()
		for id, dr := range d.drops {
			s.reportDrops(id, dr)
		}
		for _, q := range d.endpoints {
			close(q)
		}
		d.endpointWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		d.cancel()
		<-done
	}
	d.cancel()
	if n := d.dropped.Load(); n > 0 {
		s.logger.Warn("webhook deliveries dropped at shutdown", "count", n)
	}
}

// dispatch fans each queued event out to its subscribers' queues until
// Close closes the event queue.
func (s *WebhookService) dispatch() {
	d := &s.delivery
	defer d.dispatchWG.Done()
	for event := range d.events {
		if d.ctx.Err() != nil {
			d.dropped.Add(1)
			continue
		}
		s.fanOut(event)
	}
}

// fanOut queues event for every endpoint subscribed to its type.
func (s *WebhookService) fanOut(event WebhookEvent) {
	d := &s.delivery
	endpoints, err := s.repo.ListWebhooksByEvent(d.ctx, event.Type)
	if err != nil {
		s.logger.Warn("webhook event not delivered: listing subscribers failed",
			"event", event.Type, "error", err)
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		s.logger.Error("webhook event not delivered: marshal failed", "event", event.Type, "error", err)
		return
	}
	for _, ep := range endpoints {
		select {
		case s.endpointQueue(ep.ID) <- endpointDelivery{ep: ep, payload: payload, eventType: event.Type}:
		default:
			s.noteDropped(ep.ID)
		}
	}
}

// noteDropped counts a delivery dropped because endpoint id's queue is
// full. A dead endpoint's queue fills during a burst of events, so drops are
// reported in one warning with their count, at most once per
// webhookDropWarnInterval per endpoint; Close reports what is left. Only the
// dispatcher calls it.
func (s *WebhookService) noteDropped(id uuid.UUID) {
	d := &s.delivery
	dr, ok := d.drops[id]
	if !ok {
		dr = &endpointDrops{}
		d.drops[id] = dr
	}
	dr.count++
	now := d.now()
	if !dr.reportedAt.IsZero() && now.Sub(dr.reportedAt) < webhookDropWarnInterval {
		return
	}
	s.reportDrops(id, dr)
	dr.reportedAt = now
}

// reportDrops logs endpoint id's unreported drops, if any, and resets the count.
func (s *WebhookService) reportDrops(id uuid.UUID, dr *endpointDrops) {
	if dr.count == 0 {
		return
	}
	s.logger.Warn("webhook endpoint queue full, deliveries dropped", "endpoint_id", id, "count", dr.count)
	dr.count = 0
}

// endpointQueue returns the delivery queue of endpoint id, starting its
// worker on first use. Only the dispatcher calls it.
func (s *WebhookService) endpointQueue(id uuid.UUID) chan endpointDelivery {
	d := &s.delivery
	q, ok := d.endpoints[id]
	if !ok {
		q = make(chan endpointDelivery, webhookEndpointQueueSize)
		d.endpoints[id] = q
		d.endpointWG.Add(1)
		go s.deliverQueue(q)
	}
	return q
}

// deliverQueue delivers one endpoint's queue in order until Close closes it.
func (s *WebhookService) deliverQueue(q chan endpointDelivery) {
	d := &s.delivery
	defer d.endpointWG.Done()
	for item := range q {
		if d.ctx.Err() != nil {
			d.dropped.Add(1)
			continue
		}
		s.deliverToEndpoint(d.ctx, item.ep, item.payload, item.eventType)
	}
}
