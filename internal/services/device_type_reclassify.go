package services

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// deviceTypeReclassifyRepository is the part of db.HostRepository used to
// reclassify many hosts.
type deviceTypeReclassifyRepository interface {
	hostNameLister
	ListReclassifiableHostIDs(ctx context.Context, filters *db.HostFilters) ([]uuid.UUID, error)
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
}

// ErrReclassifierStopped is returned by Start once the server is shutting
// down.
var ErrReclassifierStopped = errors.NewScanError(errors.CodeCanceled,
	"device type reclassification is shutting down")

// DeviceTypeReclassifier re-runs the device type classifier over every
// inferred or unclassified host in the background, for example after the
// rules change. Manual types are never touched. One run at a time; Stop
// cancels a run and waits for it, so the server can shut down cleanly.
type DeviceTypeReclassifier struct {
	repo   deviceTypeReclassifyRepository
	logger *slog.Logger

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
	return &DeviceTypeReclassifier{repo: repo, logger: logger, ctx: ctx, cancel: cancel}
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
