package services

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// deviceTypeReclassifyRepository is the part of db.HostRepository used to
// reclassify many hosts.
type deviceTypeReclassifyRepository interface {
	RefreshKubernetes(ctx context.Context, at time.Time) error
	hostNameLister
	ListReclassifiableHostIDs(ctx context.Context, filters *db.HostFilters) ([]uuid.UUID, error)
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
	ListInferableHostIDs(ctx context.Context) ([]uuid.UUID, error)
	RefreshDeviceTypes(ctx context.Context, ids []uuid.UUID, now func() time.Time) (
		changed int, busy []uuid.UUID, err error)
	DeviceTypeRefreshBroken(ctx context.Context, failure error) bool
}

const (
	// deviceTypeRefreshInterval is how often Run goes through all hosts.
	deviceTypeRefreshInterval = time.Hour
	// deviceTypeRefreshBatch is how many hosts are read at once.
	deviceTypeRefreshBatch = 100
	// deviceTypeRefreshPause is the least time between two batches. After a batch that
	// took longer the pause is as long as the batch, so a pass uses one connection for
	// at most half of the time, also when the database is slow.
	deviceTypeRefreshPause = 250 * time.Millisecond
)

// ErrReclassifierStopped is returned by Start once the server is shutting
// down.
var ErrReclassifierStopped = errors.NewScanError(errors.CodeCanceled,
	"device type reclassification is shutting down")

// DeviceTypeReclassifier re-runs the device type classifier in the background.
// Manual and confirmed types are never touched.
//
// Start does so at the request of a user. One such run at a time; Stop cancels it and
// waits for it, so the server can shut down cleanly. Run keeps the types up to date by
// itself.
type DeviceTypeReclassifier struct {
	repo   deviceTypeReclassifyRepository
	logger *slog.Logger
	now    func() time.Time

	// last is the last host that RefreshAll tried. The next pass goes on from there,
	// so a pass that ends early does not always leave out the same hosts.
	last uuid.UUID

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	running bool
	stopped bool
}

// NewDeviceTypeReclassifier creates a reclassifier that is ready to Start.
func NewDeviceTypeReclassifier(repo deviceTypeReclassifyRepository, logger *slog.Logger) *DeviceTypeReclassifier {
	ctx, cancel := context.WithCancel(context.Background())
	return &DeviceTypeReclassifier{repo: repo, logger: logger, now: time.Now, ctx: ctx, cancel: cancel}
}

// WithClock replaces the clock that decides which evidence still counts.
func (r *DeviceTypeReclassifier) WithClock(now func() time.Time) *DeviceTypeReclassifier {
	r.now = now
	return r
}

// Start lists the hosts matching filters whose type is not manual and
// reclassifies them one by one in the background. It returns how many
// hosts it queued. A run already in progress is a conflict.
func (r *DeviceTypeReclassifier) Start(ctx context.Context, filters *db.HostFilters) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return 0, ErrReclassifierStopped
	}
	if r.running {
		return 0, errors.ErrConflictWithReason("device type reclassification", "a run is already in progress")
	}
	filters, err := resolveNameFilter(ctx, r.repo, filters)
	if err != nil {
		return 0, fmt.Errorf("list hosts to reclassify: %w", err)
	}
	ids, err := r.repo.ListReclassifiableHostIDs(ctx, filters)
	if err != nil {
		return 0, fmt.Errorf("list hosts to reclassify: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	r.running = true
	r.wg.Add(1)
	go r.run(ids)
	return len(ids), nil
}

// run reclassifies ids one at a time, logging a
// failed host and carrying on, and logs the outcome when it is done.
func (r *DeviceTypeReclassifier) run(ids []uuid.UUID) {
	defer r.wg.Done()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	if err := r.repo.RefreshKubernetes(r.ctx, r.now()); err != nil {
		r.logger.Warn("Kubernetes inventory refresh failed", "error", err)
	}
	classified, failed := 0, 0
	for _, id := range ids {
		if err := r.ctx.Err(); err != nil {
			r.logger.Warn("Device type reclassification stopped",
				"classified", classified, "failed", failed, "remaining", len(ids)-classified-failed)
			return
		}
		if err := r.repo.RefreshDeviceType(r.ctx, id); err != nil {
			failed++
			r.logger.Warn("Device type reclassification failed for host", "host_id", id, "error", err)
			continue
		}
		classified++
	}
	r.logger.Info("Device type reclassification complete", "classified", classified, "failed", failed)
}

// Stop cancels a run in progress and waits for it to return. Later Start
// calls fail.
func (r *DeviceTypeReclassifier) Stop() {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.cancel()
	r.wg.Wait()
}

// Run calls RefreshAll at once and then every hour, until ctx ends.
func (r *DeviceTypeReclassifier) Run(ctx context.Context) {
	ticker := time.NewTicker(deviceTypeRefreshInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.RefreshAll(ctx); err != nil && ctx.Err() == nil {
			r.logger.Warn("Device type refresh ended early", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RefreshAll classifies every host that has an inferred type or none, and stores what
// differs. Whatever changed since the last pass needs no notice: evidence that expired
// or was replaced, a hostname, the rules or the observation window all show in the
// result. A pass can be interrupted, repeated or done by two processes at once. In one
// process only one may run at a time.
//
// A host that fails is logged and left for the next pass. When the database is the
// cause, the pass ends, and the next one goes on after the last host it tried.
func (r *DeviceTypeReclassifier) RefreshAll(ctx context.Context) error {
	if err := r.repo.RefreshKubernetes(ctx, r.now()); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.logger.Warn("Kubernetes inventory refresh failed", "error", err)
	}
	ids, err := r.repo.ListInferableHostIDs(ctx)
	if err != nil {
		return err
	}
	first, found := slices.BinarySearchFunc(ids, r.last, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	if found {
		first++
	}
	pass := deviceTypePass{DeviceTypeReclassifier: r}
	err = pass.refresh(ctx, slices.Concat(ids[first:], ids[:first]))
	if busy := pass.busy; err == nil && len(busy) > 0 {
		// Whoever held them has most likely finished by now.
		pass.busy = nil
		err = pass.refresh(ctx, busy)
	}
	level := slog.LevelDebug
	if pass.changed+pass.failed+len(pass.busy) > 0 {
		level = slog.LevelInfo
	}
	r.logger.Log(ctx, level, "Device types refreshed",
		"hosts", len(ids), "changed", pass.changed, "failed", pass.failed, "busy", len(pass.busy))
	return err
}

// deviceTypePass is one run of RefreshAll. busy are the hosts that another transaction
// was writing to.
type deviceTypePass struct {
	*DeviceTypeReclassifier
	changed, failed int
	busy            []uuid.UUID
}

func (p *deviceTypePass) refresh(ctx context.Context, ids []uuid.UUID) error {
	var pause time.Duration // none before the first batch
	for batch := range slices.Chunk(ids, deviceTypeRefreshBatch) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		start := time.Now()
		if err := p.refreshBatch(ctx, batch); err != nil {
			return err
		}
		pause = max(deviceTypeRefreshPause, time.Since(start))
	}
	return nil
}

// refreshBatch classifies the hosts together. If that fails it tries each alone, so
// that one host that cannot be read does not hold up the others.
func (p *deviceTypePass) refreshBatch(ctx context.Context, batch []uuid.UUID) error {
	if p.try(ctx, batch) == nil {
		return nil
	}
	for i := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := p.try(ctx, batch[i:i+1])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			continue
		}
		if p.repo.DeviceTypeRefreshBroken(ctx, err) {
			return err
		}
		p.failed++
		p.logger.Warn("Device type refresh failed for host", "host_id", batch[i], "error", err)
	}
	return nil
}

func (p *deviceTypePass) try(ctx context.Context, ids []uuid.UUID) error {
	changed, busy, err := p.repo.RefreshDeviceTypes(ctx, ids, p.now)
	p.changed += changed
	p.busy = append(p.busy, busy...)
	p.last = ids[len(ids)-1]
	return err
}
