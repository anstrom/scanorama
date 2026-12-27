package discovery

import (
	"context"
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

var errStoppedByUser = errors.New(db.DiscoveryStoppedByUser)

// Runs tracks queued and scheduled discoveries by job ID. Its zero value is ready to use.
type Runs struct {
	active sync.Map // uuid.UUID -> *run
}

// Runs returns the registry shared by the engine and the API handlers.
func (e *Engine) Runs() *Runs { return &e.runs }

type run struct {
	registry *Runs
	id       uuid.UUID
	ctx      context.Context
	cancel   context.CancelCauseFunc

	// Serialize the stop's row update and cancellation with the final
	// notification decision for this run only.
	mu      sync.Mutex
	stopped bool
	writing sync.Mutex
}

func (r *Runs) start(parent context.Context, id uuid.UUID) *run {
	ctx, cancel := context.WithCancelCause(parent)
	current := &run{registry: r, id: id, ctx: ctx, cancel: cancel}
	r.active.Store(id, current)
	return current
}

// Register creates a queued run independent of the HTTP request. The caller
// must release it on submission failure or when the worker finishes.
func (r *Runs) Register(id uuid.UUID) (ctx context.Context, release func()) {
	current := r.start(context.Background(), id)
	return current.ctx, func() { current.finish() }
}

// Running reports whether this process has a run of job id.
func (r *Runs) Running(id uuid.UUID) bool {
	_, ok := r.active.Load(id)
	return ok
}

// Stop ends the row even for a job started by another process. Only a
// successful update cancels the local run. A failed update leaves it alone.
func (r *Runs) Stop(id uuid.UUID, endRow func() error) error {
	entry, ok := r.active.Load(id)
	if !ok {
		return endRow()
	}
	current := entry.(*run)
	current.mu.Lock()
	defer current.mu.Unlock()
	if err := endRow(); err != nil {
		return err
	}
	current.stopped = true
	current.cancel(errStoppedByUser)
	// Drain an in-flight write before acknowledging the stop. Do not wait
	// for a probe or for the final activity lookup.
	current.writing.Lock()
	defer current.writing.Unlock()
	r.active.CompareAndDelete(id, current)
	return nil
}

// record discards even a successful or partial sweep returned after a stop.
func (r *run) record(write func()) {
	r.writing.Lock()
	defer r.writing.Unlock()
	if r.ctx.Err() == nil {
		write()
	}
}

// finish waits for any concurrent stop to decide the outcome before the
// observer is notified. Late cleanup cannot remove a newer registration.
func (r *run) finish() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.registry.active.CompareAndDelete(r.id, r)
	r.cancel(nil)
	return r.stopped
}
