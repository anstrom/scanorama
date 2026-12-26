// Package services — scan dispatcher.
//
// The in-memory ScanQueue is bounded: when it is full, Submit returns
// ErrQueueFull. Scans therefore wait in the database instead: a scan that has
// been submitted stays 'pending' with scan_jobs.queued_at set, and the
// dispatcher hands it to the queue once a slot frees up. The backlog lives in
// the database, so it survives a restart.
package services

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

// DefaultDispatchInterval is how often the dispatcher checks for waiting
// scans when no worker has signaled a free slot.
const DefaultDispatchInterval = 5 * time.Second

// UnqueuedScanMaxAge is how long a scan may stay pending without being
// queued before the dispatcher fails it. A scan is created and then started,
// so one that was never queued after this long was orphaned (its start
// failed) rather than created to be started later.
const UnqueuedScanMaxAge = 24 * time.Hour

// unqueuedSweepInterval is how often the dispatcher looks for such scans
// after its first sweep at start.
const unqueuedSweepInterval = time.Hour

// defaultDispatchScanType is used when neither the scan nor the dispatcher
// names a scan type.
const defaultDispatchScanType = "connect"

// ScanEnqueuer submits a persisted pending scan for execution. A scan that
// cannot run right away waits as pending; it is never failed for lack of room.
type ScanEnqueuer interface {
	Enqueue(ctx context.Context, id uuid.UUID) (*db.Scan, error)
}

// dispatcherRepository is the slice of the scan repository the dispatcher uses.
type dispatcherRepository interface {
	QueueScan(ctx context.Context, id uuid.UUID) error
	ListQueuedScanIDs(ctx context.Context, limit int) ([]uuid.UUID, error)
	CountQueuedScans(ctx context.Context) (int, error)
	GetScan(ctx context.Context, id uuid.UUID) (*db.Scan, error)
	StartScan(ctx context.Context, id uuid.UUID) error
	CompleteScan(ctx context.Context, id uuid.UUID) error
	StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error
	FailUnqueuedScans(ctx context.Context, createdBefore time.Time) (int64, error)
}

// jobQueue is the slice of scanning.ScanQueue the dispatcher uses.
type jobQueue interface {
	Submit(job scanning.Job) error
	Stats() scanning.QueueStats
}

// ScanDispatcher moves scans that are waiting in the database into the
// bounded scan queue as capacity allows. All submissions of persisted scans go
// through it, so a scan is never in the queue twice.
type ScanDispatcher struct {
	repo            dispatcherRepository
	queue           jobQueue
	database        *db.DB
	runner          scanning.ScanJobExecutor
	defaultScanType string
	interval        time.Duration
	logger          *slog.Logger

	// waitObserver, when set, is told about scans that have to wait.
	waitObserver ScanWaitObserver

	mu       sync.Mutex
	inFlight map[uuid.UUID]struct{}
	// runs holds the cancel of every scan a worker has picked up, so a stop
	// can kill its nmap. Guarded by mu.
	runs map[uuid.UUID]*activeRun

	wake chan struct{}
}

// ScanWaitObserver is told when a submitted scan cannot go into the queue
// right away and waits for a free worker. It must not block.
type ScanWaitObserver interface {
	ScanWaiting(scanID, target string)
}

// NewScanDispatcher creates a dispatcher that submits waiting scans to queue.
// database is passed to the scan runner for host and port persistence.
func NewScanDispatcher(
	repo dispatcherRepository,
	queue jobQueue,
	database *db.DB,
	logger *slog.Logger,
) *ScanDispatcher {
	return &ScanDispatcher{
		repo:            repo,
		queue:           queue,
		database:        database,
		runner:          scanning.RunScanWithContext,
		defaultScanType: defaultDispatchScanType,
		interval:        DefaultDispatchInterval,
		logger:          logger.With("component", "scan_dispatcher"),
		inFlight:        make(map[uuid.UUID]struct{}),
		runs:            make(map[uuid.UUID]*activeRun),
		wake:            make(chan struct{}, 1),
	}
}

// WithRunner replaces the scan executor (used by tests).
func (d *ScanDispatcher) WithRunner(runner scanning.ScanJobExecutor) *ScanDispatcher {
	if runner != nil {
		d.runner = runner
	}
	return d
}

// WithDefaultScanType sets the scan type used when a scan row has none.
func (d *ScanDispatcher) WithDefaultScanType(scanType string) *ScanDispatcher {
	if scanType != "" {
		d.defaultScanType = scanType
	}
	return d
}

// WithWaitObserver registers o to hear about scans that wait for a worker.
// Call it before Run.
func (d *ScanDispatcher) WithWaitObserver(o ScanWaitObserver) *ScanDispatcher {
	d.waitObserver = o
	return d
}

// WithInterval sets how often the dispatcher polls for waiting scans.
func (d *ScanDispatcher) WithInterval(interval time.Duration) *ScanDispatcher {
	if interval > 0 {
		d.interval = interval
	}
	return d
}

// Enqueue marks a pending scan as waiting and tries to submit it right away.
// When the queue is full the scan stays pending and runs once a worker is
// free. It returns the scan as stored, or the error from QueueScan (not
// found, or conflict when the scan is not pending or already queued).
func (d *ScanDispatcher) Enqueue(ctx context.Context, id uuid.UUID) (*db.Scan, error) {
	if err := d.repo.QueueScan(ctx, id); err != nil {
		return nil, err
	}
	scan, err := d.repo.GetScan(ctx, id)
	if err != nil {
		// The scan is queued in the database; the next dispatch round
		// picks it up even though this read failed.
		d.Notify()
		return nil, fmt.Errorf("failed to read queued scan: %w", err)
	}
	if d.freeSlots() <= 0 || d.submit(scan) == submitRefused {
		if d.waitObserver != nil {
			d.waitObserver.ScanWaiting(scan.ID.String(), strings.Join(scan.Targets, ", "))
		}
	}
	return scan, nil
}

// freeSlots is how many more scans the dispatcher may put in the queue now.
// It keeps the queue topped up to one waiting job per worker, so workers never
// idle, and leaves the rest of the queue's capacity to discovery and
// scheduler jobs, which fail rather than wait when the queue is full.
func (d *ScanDispatcher) freeSlots() int {
	stats := d.queue.Stats()
	target := min(stats.MaxConcurrent, stats.MaxQueueSize)
	return target - stats.QueueDepth
}

// WaitingJobs returns how many jobs wait for a worker: the scans waiting in
// the database, plus the discovery and scheduler jobs in the queue, which have
// no waiting scan. Dispatched scans stay pending until a worker picks them
// up, so the database count includes them.
func (d *ScanDispatcher) WaitingJobs(ctx context.Context) (int, error) {
	scans, err := d.repo.CountQueuedScans(ctx)
	if err != nil {
		return 0, err
	}
	d.mu.Lock()
	dispatched := len(d.inFlight) - len(d.runs)
	d.mu.Unlock()
	return scans + max(0, d.queue.Stats().QueueDepth-dispatched), nil
}

// updateDepthMetric reports WaitingJobs as the scan queue depth. When it
// cannot be read the gauge keeps its last value.
func (d *ScanDispatcher) updateDepthMetric(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	waiting, err := d.WaitingJobs(ctx)
	if err != nil {
		d.logger.Warn("Failed to count waiting scans", "error", err)
		return
	}
	metrics.GetGlobalMetrics().SetScanQueueDepth(float64(waiting))
}

// Notify asks the dispatcher to look for waiting scans without waiting for
// the next tick. It never blocks.
func (d *ScanDispatcher) Notify() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run dispatches waiting scans until ctx is cancelled: once at start (to pick
// up a backlog left by a restart), on every tick, and whenever a job finishes.
// At start and every unqueuedSweepInterval it also fails scans that were
// never queued (see FailUnqueuedScans). Every dispatch round also updates the
// scan queue depth metric.
func (d *ScanDispatcher) Run(ctx context.Context) {
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	sweep := time.NewTicker(unqueuedSweepInterval)
	defer sweep.Stop()

	d.FailUnqueuedScans(ctx)
	d.DispatchPending(ctx)
	d.updateDepthMetric(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			d.FailUnqueuedScans(ctx)
			continue
		case <-ticker.C:
		case <-d.wake:
		}
		d.DispatchPending(ctx)
		d.updateDepthMetric(ctx)
	}
}

// FailUnqueuedScans fails the scans that have been pending, never queued,
// for longer than UnqueuedScanMaxAge, so they do not stay pending forever,
// and returns how many it failed.
func (d *ScanDispatcher) FailUnqueuedScans(ctx context.Context) int64 {
	n, err := d.repo.FailUnqueuedScans(ctx, time.Now().Add(-UnqueuedScanMaxAge))
	if err != nil {
		d.logger.Error("Failed to fail scans that were never queued", "error", err)
		return 0
	}
	if n > 0 {
		d.logger.Warn("Failed scans that were never queued", "count", n, "max_age", UnqueuedScanMaxAge)
	}
	return n
}

// DispatchPending submits as many waiting scans as the queue has room for,
// oldest first, and returns how many it submitted.
func (d *ScanDispatcher) DispatchPending(ctx context.Context) int {
	free := d.freeSlots()
	if free <= 0 {
		return 0
	}

	// Scans already in the channel are still pending, so they come back from
	// the query; ask for enough rows to see past them.
	d.mu.Lock()
	limit := free + len(d.inFlight)
	d.mu.Unlock()

	ids, err := d.repo.ListQueuedScanIDs(ctx, limit)
	if err != nil {
		d.logger.Error("Failed to list waiting scans", "error", err)
		return 0
	}

	submitted := 0
	for _, id := range ids {
		if submitted >= free || ctx.Err() != nil {
			break
		}
		if d.isInFlight(id) {
			continue
		}
		scan, err := d.repo.GetScan(ctx, id)
		if err != nil {
			d.logger.Warn("Failed to load waiting scan", "scan_id", id, "error", err)
			continue
		}
		switch d.submit(scan) {
		case submitRefused:
			// Queue filled up (or closed) since Stats; try again later.
			return d.logDispatched(submitted)
		case submitAlreadyInFlight:
			continue
		case submitOK:
			submitted++
		}
	}
	return d.logDispatched(submitted)
}

func (d *ScanDispatcher) logDispatched(n int) int {
	if n > 0 {
		d.logger.Info("Dispatched waiting scans", "count", n)
	}
	return n
}

// submitResult is the outcome of ScanDispatcher.submit.
type submitResult int

const (
	submitOK              submitResult = iota // job is in the queue
	submitAlreadyInFlight                     // another path already queued it
	submitRefused                             // queue full or closed; scan stays waiting
)

// submit hands scan to the queue unless it is already there. When the queue
// refuses the job the scan stays waiting in the database.
func (d *ScanDispatcher) submit(scan *db.Scan) submitResult {
	d.mu.Lock()
	if _, ok := d.inFlight[scan.ID]; ok {
		d.mu.Unlock()
		return submitAlreadyInFlight
	}
	d.inFlight[scan.ID] = struct{}{}
	d.mu.Unlock()

	if err := d.queue.Submit(d.buildJob(scan)); err != nil {
		d.release(scan.ID)
		if stderrors.Is(err, scanning.ErrQueueFull) || stderrors.Is(err, scanning.ErrQueueClosed) {
			d.logger.Info("Scan queue has no room, scan stays pending",
				"scan_id", scan.ID, "reason", err)
		} else {
			d.logger.Error("Failed to submit scan to queue", "scan_id", scan.ID, "error", err)
		}
		return submitRefused
	}
	return submitOK
}

func (d *ScanDispatcher) isInFlight(id uuid.UUID) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.inFlight[id]
	return ok
}

func (d *ScanDispatcher) release(id uuid.UUID) {
	d.mu.Lock()
	delete(d.inFlight, id)
	d.mu.Unlock()
}

// errRunCancelled is the cause a stopped scan's run context is cancelled with.
var errRunCancelled = stderrors.New("scan stopped while it ran")

// activeRun is a scan a worker has picked up and not yet finished.
type activeRun struct {
	cancel context.CancelCauseFunc
	done   chan struct{} // closed once the job has recorded its outcome
}

// trackRun registers the run of scanID, which cancel cancels.
func (d *ScanDispatcher) trackRun(scanID uuid.UUID, cancel context.CancelCauseFunc) *activeRun {
	run := &activeRun{cancel: cancel, done: make(chan struct{})}
	d.mu.Lock()
	d.runs[scanID] = run
	d.mu.Unlock()
	return run
}

// untrackRun removes run and tells CancelRun callers it has ended.
func (d *ScanDispatcher) untrackRun(scanID uuid.UUID, run *activeRun) {
	d.mu.Lock()
	if d.runs[scanID] == run {
		delete(d.runs, scanID)
	}
	d.mu.Unlock()
	close(run.done)
}

// CancelRun cancels the run of scan id, which kills its nmap, and waits
// until the job has recorded its outcome or ctx is done. It reports whether
// the scan had a run to cancel. Call it after the scan was marked stopped:
// the job then keeps the stop reason and reports ErrScanStopped.
func (d *ScanDispatcher) CancelRun(ctx context.Context, id uuid.UUID) bool {
	d.mu.Lock()
	run, ok := d.runs[id]
	d.mu.Unlock()
	if !ok {
		return false
	}
	run.cancel(errRunCancelled)
	select {
	case <-run.done:
	case <-ctx.Done():
		d.logger.Warn("Stopped scan's run has not ended yet", "scan_id", id, "error", ctx.Err())
	}
	return true
}

// ErrScanStopped is returned by a dispatched job whose scan was stopped while
// it ran: the scan stays failed and the job reports it so instead of as
// completed. The error text carries the stored reason when it can be read.
// It is scanning.ErrScanStopped, so the scan queue logs it as a stop.
var ErrScanStopped = scanning.ErrScanStopped

// defaultStoppedReason is reported when a stopped scan's reason cannot be read.
const defaultStoppedReason = "stopped"

// runWithinLimit runs a scan whose targets are within the address limit.
// CreateScan checks the limit too, but a scan stored by an older version may
// have passed a weaker check.
func (d *ScanDispatcher) runWithinLimit(
	ctx context.Context, cfg *scanning.ScanConfig, database *db.DB,
) (*scanning.ScanResult, error) {
	if err := ValidateTargetAddressCount(cfg.Targets); err != nil {
		return nil, err
	}
	return d.runner(ctx, cfg, database)
}

// buildJob turns a stored scan into a queue job. The job marks the scan
// running when a worker picks it up, and completed or failed when it ends.
func (d *ScanDispatcher) buildJob(scan *db.Scan) *dispatchedJob {
	scanID := scan.ID
	cfg := scanning.ConfigFromScan(scan, d.defaultScanType)

	job := &dispatchedJob{scanID: scanID, d: d}
	job.ScanJob = scanning.NewScanJob(scanID.String(), cfg, d.database, d.runWithinLimit,
		func(_ *scanning.ScanResult, err error) {
			ctx := context.Background()
			if err != nil {
				job.finishErr = d.markFailed(ctx, scanID, err, job.shuttingDown())
				return
			}
			completeErr := d.repo.CompleteScan(ctx, scanID)
			if completeErr == nil {
				d.logger.Info("Scan execution completed", "scan_id", scanID)
				return
			}
			job.finishErr = d.notCompletedError(ctx, scanID, completeErr)
		})
	return job
}

// notCompletedError is what a job reports when its runner finished but
// CompleteScan failed. The job marked the scan running when it started, so a
// conflict means the scan was stopped while it ran (ErrScanStopped, with the
// stored reason when it can be read), and not found that its row was deleted
// while it ran. Any other error leaves the
// scan's stored status unknown, and the job reports that error rather than a
// completion the database does not record.
func (d *ScanDispatcher) notCompletedError(ctx context.Context, scanID uuid.UUID, completeErr error) error {
	if ended := d.endedWhileRunning(ctx, scanID, completeErr); ended != nil {
		return ended
	}
	d.logger.Error("Failed to mark scan completed", "scan_id", scanID, "error", completeErr)
	return fmt.Errorf("failed to mark scan %s completed: %w", scanID, completeErr)
}

// markFailed records a runner error as the scan's failure. A scan that was
// stopped while it ran is already failed with its stop reason, which it
// keeps: the job then reports ErrScanStopped with that reason, so the event
// matches the stored scan, and the runner error is logged at info. A scan
// deleted while it ran reports that instead. It returns the error the job
// reports instead of runErr, or nil.
func (d *ScanDispatcher) markFailed(ctx context.Context, scanID uuid.UUID, runErr error, shuttingDown bool) error {
	stopErr := d.repo.StopScan(ctx, scanID, failureMessage(runErr, shuttingDown))
	if ended := d.endedWhileRunning(ctx, scanID, stopErr); ended != nil {
		d.logger.Info("Scan's runner ended with an error after the scan ended", "scan_id", scanID, "error", runErr)
		return ended
	}
	d.logger.Error("Scan execution failed", "scan_id", scanID, "error", runErr)
	if stopErr != nil {
		d.logger.Error("Failed to mark scan failed", "scan_id", scanID, "error", stopErr)
	}
	return nil
}

// errScanDeleted is reported for a scan whose row was deleted while it ran.
var errScanDeleted = stderrors.New("scan was deleted while it ran")

// endedWhileRunning returns the error a job reports when err, from moving a
// running scan to its final status, says the scan ended some other way
// meanwhile: a conflict means it was stopped (it is already failed) and
// gives an ErrScanStopped error, not found means it was deleted and gives
// errScanDeleted. It returns nil for any other err.
func (d *ScanDispatcher) endedWhileRunning(ctx context.Context, scanID uuid.UUID, err error) error {
	switch {
	case errors.IsConflict(err):
		d.logger.Info("Scan was stopped while it ran, leaving it failed", "scan_id", scanID)
		return stoppedError(d.stopReason(ctx, scanID))
	case errors.IsNotFound(err):
		d.logger.Warn("Scan was deleted while it ran", "scan_id", scanID)
		return errScanDeleted
	default:
		return nil
	}
}

// stopReason reads why a stopped scan ended, or defaultStoppedReason when
// the scan or its reason cannot be read.
func (d *ScanDispatcher) stopReason(ctx context.Context, scanID uuid.UUID) string {
	scan, err := d.repo.GetScan(ctx, scanID)
	if err != nil || scan.ErrorMessage == nil || *scan.ErrorMessage == "" {
		return defaultStoppedReason
	}
	return *scan.ErrorMessage
}

// stoppedError wraps ErrScanStopped with the reason the scan was stopped.
func stoppedError(reason string) error {
	return fmt.Errorf("%w: %s", ErrScanStopped, reason)
}

// failureMessage is the error_message stored for a scan that failed with err.
// A scan a graceful shutdown cut off gets db.ScanShutdownMessage, so it reads
// like one a restart interrupted and auto-progression does not treat it as a
// finished run of its stage. That covers nmap halted by the server's Stop
// and, since the daemon cancels the workers' context before it stops the
// server, a run whose worker context was cancelled (shuttingDown).
func failureMessage(err error, shuttingDown bool) string {
	if shuttingDown || stderrors.Is(err, nmapexec.ErrHalted) {
		return db.ScanShutdownMessage
	}
	return err.Error()
}

// dispatchedJob wraps a ScanJob with the pending→running transition and the
// dispatcher's in-flight bookkeeping.
type dispatchedJob struct {
	*scanning.ScanJob
	scanID uuid.UUID
	d      *ScanDispatcher
	// finishErr is set by the scan's completion callback when the scan was
	// stopped or deleted while it ran, or the runner finished but the scan
	// could not be marked completed; Execute returns it in place of the
	// runner's outcome. Written and read on the worker goroutine running the
	// job.
	finishErr error
	// workerCtx is the context the queue ran the job under; it is done once
	// the scan queue is shutting down. Set by Execute.
	workerCtx context.Context
}

// shuttingDown reports whether the queue's workers are being stopped.
func (j *dispatchedJob) shuttingDown() bool {
	return j.workerCtx != nil && j.workerCtx.Err() != nil
}

// Execute marks the scan running and runs it under a context CancelRun
// cancels. A scan that is no longer pending (cancelled or deleted while
// waiting) is skipped. A scan stopped
// while it ran returns an ErrScanStopped error even when the runner finished,
// and a scan that could not be marked completed returns that error.
func (j *dispatchedJob) Execute(ctx context.Context) error {
	defer func() {
		j.d.release(j.scanID)
		j.d.Notify()
	}()

	// Tracked before StartScan, so a stop that lands once the scan is
	// running always finds the run to cancel.
	j.workerCtx = ctx
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	run := j.d.trackRun(j.scanID, cancel)
	defer j.d.untrackRun(j.scanID, run)

	if err := j.d.repo.StartScan(ctx, j.scanID); err != nil {
		if errors.IsConflict(err) || errors.IsNotFound(err) {
			j.d.logger.Info("Scan is no longer waiting, skipping", "scan_id", j.scanID, "reason", err)
			return nil
		}
		// Left pending and queued: the next dispatch round retries it.
		return fmt.Errorf("failed to mark scan %s running: %w", j.scanID, err)
	}
	err := j.ScanJob.Execute(runCtx)
	if j.finishErr != nil {
		return j.finishErr
	}
	return err
}
