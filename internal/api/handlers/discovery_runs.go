package handlers

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// DiscoveryRuns tracks the discovery runs this process started, so
// POST /discovery/{id}/stop cancels a run whichever endpoint started it:
// POST /discovery/{id}/start or POST /networks/{id}/discover.
type DiscoveryRuns struct {
	mu      sync.Mutex
	cancels map[uuid.UUID]context.CancelFunc
}

// NewDiscoveryRuns returns an empty registry.
func NewDiscoveryRuns() *DiscoveryRuns {
	return &DiscoveryRuns{cancels: make(map[uuid.UUID]context.CancelFunc)}
}

// start registers a run of job id. It returns the context a stop cancels,
// the func that cancels it, and the func that unregisters the run when it
// ends.
func (r *DiscoveryRuns) start(id uuid.UUID) (ctx context.Context, cancel context.CancelFunc, done func()) {
	ctx, cancel = context.WithCancel(context.Background())
	r.mu.Lock()
	r.cancels[id] = cancel
	r.mu.Unlock()
	return ctx, cancel, func() {
		r.mu.Lock()
		delete(r.cancels, id)
		r.mu.Unlock()
	}
}

// cancel cancels the run of job id, if this process has one.
func (r *DiscoveryRuns) cancel(id uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cancel, ok := r.cancels[id]; ok {
		cancel()
		delete(r.cancels, id)
	}
}

// running reports whether this process has a run of job id.
func (r *DiscoveryRuns) running(id uuid.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.cancels[id]
	return ok
}
