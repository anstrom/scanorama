package services

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

// fakeDispatchRepo keeps scan state in memory and mirrors the repository's
// conditional transitions.
type fakeDispatchRepo struct {
	mu       sync.Mutex
	status   map[uuid.UUID]string
	queuedAt map[uuid.UUID]time.Time
	errMsg   map[uuid.UUID]string
	created  map[uuid.UUID]time.Time
	order    []uuid.UUID // queue order

	startErr    error
	listErr     error
	countErr    error              // returned by CountQueuedScans when set
	stopErr     error              // returned by StopScan when set
	getErr      error              // returned by GetScan when set
	completeErr error              // returned by CompleteScan when set
	runOptions  *db.ScanRunOptions // returned on every GetScan
	sweepErr    error              // returned by FailUnqueuedScans when set
	targets     []string           // returned on every GetScan when set
	onStart     func()             // runs after StartScan when set
}

func newFakeDispatchRepo() *fakeDispatchRepo {
	return &fakeDispatchRepo{
		status:   map[uuid.UUID]string{},
		queuedAt: map[uuid.UUID]time.Time{},
		errMsg:   map[uuid.UUID]string{},
		created:  map[uuid.UUID]time.Time{},
	}
}

func (r *fakeDispatchRepo) add(id uuid.UUID) {
	r.addCreated(id, time.Now())
}

// addCreated adds a pending scan created at createdAt.
func (r *fakeDispatchRepo) addCreated(id uuid.UUID, createdAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status[id] = db.ScanJobStatusPending
	r.created[id] = createdAt
}

func (r *fakeDispatchRepo) FailUnqueuedScans(_ context.Context, createdBefore time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sweepErr != nil {
		return 0, r.sweepErr
	}
	var n int64
	for id, st := range r.status {
		_, queued := r.queuedAt[id]
		if st != db.ScanJobStatusPending || queued || !r.created[id].Before(createdBefore) {
			continue
		}
		r.status[id] = db.ScanJobStatusFailed
		r.errMsg[id] = db.UnqueuedScanMessage
		n++
	}
	return n, nil
}

func (r *fakeDispatchRepo) get(id uuid.UUID) (status string, queued bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, queued = r.queuedAt[id]
	return r.status[id], queued
}

func (r *fakeDispatchRepo) QueueScan(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.status[id]
	if !ok {
		return errors.ErrNotFoundWithID("scan", id.String())
	}
	if _, queued := r.queuedAt[id]; st != db.ScanJobStatusPending || queued {
		return errors.ErrConflictWithReason("scan", "not startable")
	}
	r.queuedAt[id] = time.Now()
	r.order = append(r.order, id)
	return nil
}

func (r *fakeDispatchRepo) ListQueuedScanIDs(_ context.Context, limit int) ([]uuid.UUID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listErr != nil {
		return nil, r.listErr
	}
	ids := make([]uuid.UUID, 0)
	for _, id := range r.order {
		if len(ids) >= limit {
			break
		}
		if r.status[id] == db.ScanJobStatusPending {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (r *fakeDispatchRepo) CountQueuedScans(ctx context.Context) (int, error) {
	if r.countErr != nil {
		return 0, r.countErr
	}
	ids, err := r.ListQueuedScanIDs(ctx, math.MaxInt)
	return len(ids), err
}

func (r *fakeDispatchRepo) GetScan(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		return nil, r.getErr
	}
	st, ok := r.status[id]
	if !ok {
		return nil, errors.ErrNotFoundWithID("scan", id.String())
	}
	scan := &db.Scan{
		ID: id, Status: st, Targets: []string{"10.0.0.1"}, Ports: "22",
		Options:    map[string]any{"os_detection": true},
		RunOptions: r.runOptions,
	}
	if r.targets != nil {
		scan.Targets = r.targets
	}
	if msg, ok := r.errMsg[id]; ok {
		scan.ErrorMessage = &msg
	}
	return scan, nil
}

func (r *fakeDispatchRepo) transition(id uuid.UUID, from, to string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.status[id]
	if !ok {
		return errors.ErrNotFoundWithID("scan", id.String())
	}
	if st != from {
		return errors.ErrConflictWithReason("scan", fmt.Sprintf("in state %q", st))
	}
	r.status[id] = to
	return nil
}

func (r *fakeDispatchRepo) StartScan(_ context.Context, id uuid.UUID) error {
	if r.startErr != nil {
		return r.startErr
	}
	if r.onStart != nil {
		defer r.onStart()
	}
	return r.transition(id, db.ScanJobStatusPending, db.ScanJobStatusRunning)
}

func (r *fakeDispatchRepo) CompleteScan(_ context.Context, id uuid.UUID) error {
	if r.completeErr != nil {
		return r.completeErr
	}
	return r.transition(id, db.ScanJobStatusRunning, db.ScanJobStatusCompleted)
}

func (r *fakeDispatchRepo) StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopErr != nil {
		return r.stopErr
	}
	if r.status[id] == db.ScanJobStatusFailed {
		return errors.ErrConflictWithReason("scan", "already failed") // as the repository's WHERE status
	}
	if len(errMsg) > 0 {
		r.errMsg[id] = errMsg[0]
	}
	r.status[id] = db.ScanJobStatusFailed
	return nil
}

// fakeJobQueue accepts up to capacity jobs and runs them on demand.
type fakeJobQueue struct {
	mu       sync.Mutex
	capacity int
	workers  int // MaxConcurrent; defaults to capacity
	jobs     []scanning.Job
	err      error // returned by Submit when set
}

func (q *fakeJobQueue) Submit(job scanning.Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	if len(q.jobs) >= q.capacity {
		return scanning.ErrQueueFull
	}
	q.jobs = append(q.jobs, job)
	return nil
}

func (q *fakeJobQueue) Stats() scanning.QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	workers := q.workers
	if workers == 0 {
		workers = q.capacity
	}
	return scanning.QueueStats{QueueDepth: len(q.jobs), MaxQueueSize: q.capacity, MaxConcurrent: workers}
}

// runNext pops the oldest job and executes it, like a worker would.
func (q *fakeJobQueue) runNext(t *testing.T) error {
	t.Helper()
	q.mu.Lock()
	require.NotEmpty(t, q.jobs, "no job to run")
	job := q.jobs[0]
	q.jobs = q.jobs[1:]
	q.mu.Unlock()
	return job.Execute(context.Background())
}

func (q *fakeJobQueue) ids() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.jobs))
	for _, j := range q.jobs {
		out = append(out, j.ID())
	}
	return out
}

type runnerSpy struct {
	mu    sync.Mutex
	calls []*scanning.ScanConfig
	err   error
	// during, when set, runs while the scan is running.
	during func()
}

func (s *runnerSpy) run(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
	if s.during != nil {
		s.during()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, cfg)
	if s.err != nil {
		return nil, s.err
	}
	return &scanning.ScanResult{}, nil
}

func (s *runnerSpy) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func newTestDispatcher(capacity int) (*ScanDispatcher, *fakeDispatchRepo, *fakeJobQueue, *runnerSpy) {
	repo := newFakeDispatchRepo()
	queue := &fakeJobQueue{capacity: capacity}
	spy := &runnerSpy{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := NewScanDispatcher(repo, queue, nil, logger).WithRunner(spy.run).WithDefaultScanType("syn")
	return d, repo, queue, spy
}

func TestScanDispatcher_EnqueueRunsScanThroughLifecycle(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(2)
	id := uuid.New()
	repo.add(id)

	scan, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusPending, scan.Status, "a submitted scan is pending until a worker takes it")
	assert.Equal(t, []string{id.String()}, queue.ids())

	require.NoError(t, queue.runNext(t))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusCompleted, status)
	require.Equal(t, 1, spy.count())
	cfg := spy.calls[0]
	assert.Equal(t, "syn", cfg.ScanType, "empty scan type falls back to the default")
	assert.True(t, cfg.OSDetection)
	assert.Equal(t, &id, cfg.ScanID)
	assert.False(t, d.isInFlight(id), "finished scan leaves the in-flight set")
}

func TestScanDispatcher_AppliesProfileRunOptions(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	profile := quickProfile()
	profile.Timing = "polite"
	profile.Options = db.JSONB(`{"max_rate_pps":100,"host_timeout":90500000000}`)
	input := createWithProfile(t, profile, db.CreateScanInput{Name: "queued", Targets: []string{"192.0.2.1"}})
	repo.runOptions = input.RunOptions
	id := uuid.New()
	repo.add(id)

	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	require.NoError(t, queue.runNext(t))

	require.Equal(t, 1, spy.count())
	cfg := spy.calls[0]
	assert.Equal(t, "polite", cfg.Timing)
	assert.Equal(t, []string{"banner"}, cfg.Scripts)
	assert.Equal(t, 100, cfg.MaxRatePPS)
	assert.Equal(t, 90500*time.Millisecond, cfg.HostTimeout)
}

func TestScanDispatcher_EnqueueOnFullQueueLeavesScanPending(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	busy, waiting := uuid.New(), uuid.New()
	repo.add(busy)
	repo.add(waiting)

	_, err := d.Enqueue(context.Background(), busy)
	require.NoError(t, err)

	scan, err := d.Enqueue(context.Background(), waiting)
	require.NoError(t, err, "a full queue is not an error")
	assert.Equal(t, db.ScanJobStatusPending, scan.Status)

	status, queued := repo.get(waiting)
	assert.Equal(t, db.ScanJobStatusPending, status, "never marked failed")
	assert.True(t, queued)
	assert.Equal(t, []string{busy.String()}, queue.ids())
	assert.False(t, d.isInFlight(waiting))

	// The busy scan finishes; the next dispatch round picks up the waiting one.
	require.NoError(t, queue.runNext(t))
	assert.Equal(t, 1, d.DispatchPending(context.Background()))
	require.NoError(t, queue.runNext(t))

	status, _ = repo.get(waiting)
	assert.Equal(t, db.ScanJobStatusCompleted, status)
	assert.Equal(t, 2, spy.count())
}

func TestScanDispatcher_EnqueuePropagatesQueueScanErrors(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)

	_, err := d.Enqueue(context.Background(), uuid.New())
	assert.True(t, errors.IsNotFound(err), "got %v", err)

	id := uuid.New()
	repo.add(id)
	_, err = d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	_, err = d.Enqueue(context.Background(), id)
	assert.True(t, errors.IsConflict(err), "second enqueue conflicts, got %v", err)
	assert.Len(t, queue.ids(), 1)
}

func TestScanDispatcher_DispatchPendingFillsFreeSlotsOldestFirst(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(2)
	queue.err = scanning.ErrQueueFull // reject while enqueuing
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	for _, id := range ids {
		repo.add(id)
		_, err := d.Enqueue(context.Background(), id)
		require.NoError(t, err)
	}
	queue.err = nil

	assert.Equal(t, 2, d.DispatchPending(context.Background()))
	assert.Equal(t, []string{ids[0].String(), ids[1].String()}, queue.ids())

	// The two in the channel are still pending; they must not be submitted again.
	assert.Equal(t, 0, d.DispatchPending(context.Background()))
	require.NoError(t, queue.runNext(t))
	assert.Equal(t, 1, d.DispatchPending(context.Background()))
	assert.Equal(t, []string{ids[1].String(), ids[2].String()}, queue.ids())
}

// TestScanDispatcher_LeavesQueueHeadroom verifies that a backlog fills the
// queue only to one waiting job per worker, so discovery and scheduler jobs
// sharing the queue still find room.
func TestScanDispatcher_LeavesQueueHeadroom(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(10)
	queue.workers = 2
	ids := make([]uuid.UUID, 5)
	for i := range ids {
		ids[i] = uuid.New()
		repo.add(ids[i])
		require.NoError(t, repo.QueueScan(context.Background(), ids[i]))
	}

	assert.Equal(t, 2, d.DispatchPending(context.Background()))
	assert.Equal(t, []string{ids[0].String(), ids[1].String()}, queue.ids())

	// Enqueue respects the same limit: the scan waits in the database.
	extra := uuid.New()
	repo.add(extra)
	_, err := d.Enqueue(context.Background(), extra)
	require.NoError(t, err)
	assert.Len(t, queue.ids(), 2)
	status, queued := repo.get(extra)
	assert.Equal(t, db.ScanJobStatusPending, status)
	assert.True(t, queued)
}

func TestScanDispatcher_SkipsScanCancelledWhileWaiting(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	require.NoError(t, repo.StopScan(context.Background(), id))
	require.NoError(t, queue.runNext(t))

	assert.Equal(t, 0, spy.count(), "a cancelled scan does not run")
	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.False(t, d.isInFlight(id))
}

func TestScanDispatcher_RunnerErrorMarksScanFailed(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	spy.err = fmt.Errorf("nmap exploded")
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	require.Error(t, queue.runNext(t))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, "nmap exploded", repo.errMsg[id])
}

// The scan record of a scan whose targets nmap all rejected names them.
func TestScanDispatcher_RejectedTargetsReachScanRecord(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return nil, nil, &nmapexec.NoTargetsError{Skipped: nmapexec.SkippedTargets(
			[]string{`Failed to resolve "nosuch.example".`})}
	})
	d, repo, queue, _ := newTestDispatcher(1)
	d.runner = scanning.RunScanWithContext
	repo.targets = []string{"nosuch.example"}
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	require.Error(t, queue.runNext(t))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Contains(t, repo.errMsg[id], "nosuch.example (host name does not resolve)")
}

// A scan stored before octet ranges counted toward the address limit must not
// run, whether it is started now or was already waiting.
func TestScanDispatcher_StoredScanOverAddressLimitFails(t *testing.T) {
	start := map[string]func(*ScanDispatcher, *fakeDispatchRepo, uuid.UUID) error{
		"started": func(d *ScanDispatcher, _ *fakeDispatchRepo, id uuid.UUID) error {
			_, err := d.Enqueue(context.Background(), id)
			return err
		},
		"waiting": func(d *ScanDispatcher, repo *fakeDispatchRepo, id uuid.UUID) error {
			err := repo.QueueScan(context.Background(), id)
			d.DispatchPending(context.Background())
			return err
		},
	}
	for name, enqueue := range start {
		t.Run(name, func(t *testing.T) {
			d, repo, queue, spy := newTestDispatcher(2)
			repo.targets = []string{"10.0-255.0-255.0-255"}
			id := uuid.New()
			repo.add(id)
			require.NoError(t, enqueue(d, repo, id))

			require.ErrorContains(t, queue.runNext(t), "too large")

			status, _ := repo.get(id)
			assert.Equal(t, db.ScanJobStatusFailed, status)
			assert.Contains(t, repo.errMsg[id], "too large")
			assert.Zero(t, spy.count(), "nmap must not run")
			assert.False(t, d.isInFlight(id))
		})
	}
}

// A scan stopped just before the check keeps its stop reason.
func TestScanDispatcher_StoredScanOverAddressLimitStopped(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(2)
	repo.targets = []string{"10.0-255.0-255.0-255"}
	repo.stopErr = errors.ErrConflictWithReason("scan", "already failed")
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	require.ErrorIs(t, queue.runNext(t), ErrScanStopped)
}

// A shutdown right after the scan was marked running must not leave it running:
// the failure is stored although the worker's context is done.
func TestScanDispatcher_StoredScanOverAddressLimitAtShutdown(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(2)
	repo.targets = []string{"10.0-255.0-255.0-255"}
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	repo.onStart = cancel

	require.Error(t, queue.jobs[0].Execute(ctx))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Zero(t, spy.count())
}

// TestScanDispatcher_ScanStoppedWhileRunningStaysFailed covers a scan stopped
// through the API while its runner is still going: when the runner finishes
// the scan stays failed with its reason, and the job reports it as stopped
// rather than completed.
func TestScanDispatcher_ScanStoppedWhileRunningStaysFailed(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	id := uuid.New()
	repo.add(id)
	spy.during = func() {
		require.NoError(t, repo.StopScan(context.Background(), id, "stopped by user"))
	}
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	err = queue.runNext(t)
	require.ErrorIs(t, err, ErrScanStopped)
	assert.Equal(t, "scan stopped: stopped by user", err.Error())

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, "stopped by user", repo.errMsg[id])
	assert.False(t, d.isInFlight(id))
}

// TestScanDispatcher_RunnerFinishedButNotCompleted pins what a job reports
// when its runner finished but the scan could not be marked completed: never
// a completion the database does not record.
func TestScanDispatcher_RunnerFinishedButNotCompleted(t *testing.T) {
	tests := []struct {
		name string
		// during runs while the scan runs, with the repository and scan ID.
		during  func(repo *fakeDispatchRepo, id uuid.UUID)
		wantErr string
		stopped bool
	}{
		{
			name: "stopped, reason unreadable",
			during: func(repo *fakeDispatchRepo, id uuid.UUID) {
				_ = repo.StopScan(context.Background(), id, "stopped by user")
				repo.getErr = fmt.Errorf("connection reset")
			},
			wantErr: "scan stopped: stopped",
			stopped: true,
		},
		{
			name: "deleted while running",
			during: func(repo *fakeDispatchRepo, id uuid.UUID) {
				repo.completeErr = errors.ErrNotFoundWithID("scan", id.String())
			},
			wantErr: "scan was deleted while it ran",
			stopped: false, // nobody stopped it
		},
		{
			name: "database error",
			during: func(repo *fakeDispatchRepo, _ uuid.UUID) {
				repo.completeErr = fmt.Errorf("connection reset")
			},
			wantErr: "connection reset",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, repo, queue, spy := newTestDispatcher(1)
			id := uuid.New()
			repo.add(id)
			spy.during = func() { tc.during(repo, id) }
			_, err := d.Enqueue(context.Background(), id)
			require.NoError(t, err)

			err = queue.runNext(t)
			require.Error(t, err, "the job must not report a completion")
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Equal(t, tc.stopped, stderrors.Is(err, ErrScanStopped))
			status, _ := repo.get(id)
			assert.NotEqual(t, db.ScanJobStatusCompleted, status)
		})
	}
}

// TestScanDispatcher_RunnerErrorAfterStopKeepsStopReason covers a runner that
// fails after the scan was stopped: the scan keeps its stop reason and the
// job reports the stop, not the runner's error.
func TestScanDispatcher_RunnerErrorAfterStopKeepsStopReason(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	spy.err = fmt.Errorf("nmap exited with status 1")
	id := uuid.New()
	repo.add(id)
	spy.during = func() {
		require.NoError(t, repo.StopScan(context.Background(), id, "stopped by user"))
	}
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	err = queue.runNext(t)
	require.ErrorIs(t, err, ErrScanStopped)
	assert.Equal(t, "scan stopped: stopped by user", err.Error())
	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, "stopped by user", repo.errMsg[id])
}

// TestScanDispatcher_RunnerErrorNotRecorded pins what a job reports when its
// runner failed and the scan could not be marked failed.
func TestScanDispatcher_RunnerErrorNotRecorded(t *testing.T) {
	tests := []struct {
		name    string
		stopErr func(id uuid.UUID) error
		wantErr error
	}{
		{
			name:    "deleted while it ran",
			stopErr: func(id uuid.UUID) error { return errors.ErrNotFoundWithID("scan", id.String()) },
			wantErr: errScanDeleted,
		},
		{
			name:    "database error",
			stopErr: func(uuid.UUID) error { return fmt.Errorf("connection reset") },
			wantErr: nil, // the runner's own error
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, repo, queue, spy := newTestDispatcher(1)
			runErr := fmt.Errorf("nmap exited with status 1")
			spy.err = runErr
			id := uuid.New()
			repo.add(id)
			repo.stopErr = tc.stopErr(id)
			_, err := d.Enqueue(context.Background(), id)
			require.NoError(t, err)

			err = queue.runNext(t)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.ErrorIs(t, err, runErr)
			}
			assert.False(t, stderrors.Is(err, ErrScanStopped))
		})
	}
}

// TestScanDispatcher_ShutdownHaltRecordsShutdownMessage verifies that a scan
// whose nmap a graceful shutdown halted is stored with db.ScanShutdownMessage
// rather than the raw error, so auto-progression can tell it never finished.
func TestScanDispatcher_ShutdownHaltRecordsShutdownMessage(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	// The error as RunScanWithContext returns it: wrapped twice.
	spy.err = errors.WrapScanError(errors.CodeScanFailed, "scanner execution failed",
		&scanning.ExecError{Op: "run scan", Err: nmapexec.ErrHalted})
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	require.Error(t, queue.runNext(t))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, db.ScanShutdownMessage, repo.errMsg[id])
}

func TestFailureMessage(t *testing.T) {
	assert.Equal(t, "nmap exploded", failureMessage(fmt.Errorf("nmap exploded"), false))
	assert.Equal(t, db.ScanShutdownMessage, failureMessage(fmt.Errorf("run: %w", nmapexec.ErrHalted), false))
	assert.Equal(t, "run: nmap scan interrupted", failureMessage(fmt.Errorf("run: %w", nmap.ErrScanInterrupt), false),
		"a cancelled scan that was not halted keeps its own message")
	assert.Equal(t, db.ScanShutdownMessage, failureMessage(fmt.Errorf("run: %w", nmap.ErrScanInterrupt), true),
		"a scan cut off while the workers shut down reads as interrupted by shutdown")
}

// TestScanDispatcher_WorkerShutdownRecordsShutdownMessage covers the daemon's
// shutdown order: it cancels the workers' context before the server halts
// nmap, so nmap reports a plain interrupt. The scan must still be stored as
// interrupted by shutdown, not as a generic execution failure (#1314).
func TestScanDispatcher_WorkerShutdownRecordsShutdownMessage(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)
	workerCtx, shutdown := context.WithCancel(context.Background())
	d.WithRunner(func(ctx context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		shutdown()
		<-ctx.Done()
		return nil, errors.WrapScanError(errors.CodeScanFailed, "scanner execution failed",
			&scanning.ExecError{Op: "run scan", Err: nmap.ErrScanInterrupt})
	})
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	job := queue.jobs[0]

	require.Error(t, job.Execute(workerCtx))

	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, db.ScanShutdownMessage, repo.errMsg[id])
}

func TestScanDispatcher_StartScanDBErrorLeavesScanWaiting(t *testing.T) {
	d, repo, queue, spy := newTestDispatcher(1)
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	repo.startErr = fmt.Errorf("connection reset")
	require.Error(t, queue.runNext(t))
	assert.Equal(t, 0, spy.count())
	assert.False(t, d.isInFlight(id))

	repo.startErr = nil
	assert.Equal(t, 1, d.DispatchPending(context.Background()), "retried on the next round")
	require.NoError(t, queue.runNext(t))
	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusCompleted, status)
}

func TestScanDispatcher_DispatchPendingListError(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	repo.listErr = fmt.Errorf("db down")
	assert.Equal(t, 0, d.DispatchPending(context.Background()))
}

func TestScanDispatcher_RunPicksUpBacklogAndStops(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)
	d.WithInterval(time.Hour)
	id := uuid.New()
	repo.add(id)
	// Simulate a scan left waiting by a previous process.
	require.NoError(t, repo.QueueScan(context.Background(), id))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()

	require.Eventually(t, func() bool { return len(queue.ids()) == 1 }, time.Second, 5*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// waitRecorder records ScanWaiting calls.
type waitRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (w *waitRecorder) ScanWaiting(scanID, target string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, scanID+"|"+target)
}

func TestScanDispatcher_WaitObserverHearsOnlyWaitingScans(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	rec := &waitRecorder{}
	d.WithWaitObserver(rec)
	running, waiting := uuid.New(), uuid.New()
	repo.add(running)
	repo.add(waiting)

	_, err := d.Enqueue(context.Background(), running)
	require.NoError(t, err)
	assert.Empty(t, rec.calls, "a scan that went straight into the queue is not waiting")

	scan, err := d.Enqueue(context.Background(), waiting)
	require.NoError(t, err)
	assert.Equal(t, []string{waiting.String() + "|" + strings.Join(scan.Targets, ", ")}, rec.calls)
}

// TestDispatchedJob_IsAScanJobWithResult pins what the activity feed relies
// on to report dispatched scans: the scan job type and a Result method.
func TestDispatchedJob_IsAScanJobWithResult(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	id := uuid.New()
	repo.add(id)
	scan, err := repo.GetScan(context.Background(), id)
	require.NoError(t, err)

	var job scanning.Job = d.buildJob(scan)
	assert.Equal(t, "scan", job.Type())
	_, ok := job.(interface{ Result() *scanning.ScanResult })
	assert.True(t, ok)
}

// TestScanDispatcher_StopCancelsRunningScan covers stopping a scan mid-run:
// CancelRun cancels the run's context (which kills nmap), waits until the
// job has recorded its outcome, and the job counts as stopped with the
// user's reason; nothing marks it completed.
func TestScanDispatcher_StopCancelsRunningScan(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)
	started := make(chan struct{})
	var cause error
	d.WithRunner(func(ctx context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		close(started)
		<-ctx.Done() // nmap runs until its context is cancelled
		cause = context.Cause(ctx)
		return nil, errors.WrapScanError(errors.CodeScanFailed, "scanner execution failed",
			&scanning.ExecError{Op: "run scan", Err: nmap.ErrScanInterrupt})
	})
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)

	jobErr := make(chan error, 1)
	go func() { jobErr <- queue.runNext(t) }()
	<-started

	require.NoError(t, repo.StopScan(context.Background(), id, "stopped by user"))
	assert.True(t, d.CancelRun(context.Background(), id))
	// CancelRun waited for the run: the runner has already seen the cancel.
	assert.ErrorIs(t, cause, errRunCancelled)

	select {
	case err := <-jobErr:
		require.ErrorIs(t, err, ErrScanStopped, "a stopped scan counts as stopped, not failed")
	case <-time.After(time.Second):
		t.Fatal("the job did not return")
	}
	status, _ := repo.get(id)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, "stopped by user", repo.errMsg[id], "the stop reason is kept")
	assert.False(t, d.CancelRun(context.Background(), id), "the run is untracked once it ended")
}

func TestScanDispatcher_CancelRunWithoutRun(t *testing.T) {
	d, _, _, _ := newTestDispatcher(1)
	assert.False(t, d.CancelRun(context.Background(), uuid.New()))
}

// TestScanDispatcher_CancelRunGivesUpWhenCtxDone covers a run that does not
// end in time: CancelRun stops waiting once its context is done.
func TestScanDispatcher_CancelRunGivesUpWhenCtxDone(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)
	started, release := make(chan struct{}), make(chan struct{})
	d.WithRunner(func(context.Context, *scanning.ScanConfig, *db.DB) (*scanning.ScanResult, error) {
		close(started)
		<-release // ignores cancellation
		return &scanning.ScanResult{}, nil
	})
	id := uuid.New()
	repo.add(id)
	_, err := d.Enqueue(context.Background(), id)
	require.NoError(t, err)
	jobErr := make(chan error, 1)
	go func() { jobErr <- queue.runNext(t) }()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	assert.True(t, d.CancelRun(ctx, id))

	close(release)
	require.NoError(t, <-jobErr)
}

// TestScanDispatcher_RunFailsScansNeverQueued covers the startup sweep
// (#1309): a scan pending and never queued for longer than
// UnqueuedScanMaxAge is failed with a clear reason when the dispatcher
// starts, while a freshly created scan and a queued one are left alone.
func TestScanDispatcher_RunFailsScansNeverQueued(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(1)
	d.WithInterval(time.Hour)
	orphan, fresh, queuedOld := uuid.New(), uuid.New(), uuid.New()
	old := time.Now().Add(-UnqueuedScanMaxAge - time.Hour)
	repo.addCreated(orphan, old)
	repo.add(fresh)
	repo.addCreated(queuedOld, old)
	require.NoError(t, repo.QueueScan(context.Background(), queuedOld))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	require.Eventually(t, func() bool { return len(queue.ids()) == 1 }, time.Second, 5*time.Millisecond)
	cancel()
	<-done

	status, _ := repo.get(orphan)
	assert.Equal(t, db.ScanJobStatusFailed, status)
	assert.Equal(t, db.UnqueuedScanMessage, repo.errMsg[orphan])
	status, queued := repo.get(fresh)
	assert.Equal(t, db.ScanJobStatusPending, status, "a scan created recently may still be started")
	assert.False(t, queued)
	status, _ = repo.get(queuedOld)
	assert.Equal(t, db.ScanJobStatusPending, status, "a queued scan waits for a worker")
	assert.Equal(t, []string{queuedOld.String()}, queue.ids())
}

func TestScanDispatcher_FailUnqueuedScansError(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	repo.sweepErr = fmt.Errorf("db down")
	assert.Zero(t, d.FailUnqueuedScans(context.Background()))
}

func TestScanDispatcher_StoredIPv6(t *testing.T) {
	for _, target := range []string{"2001:db8::1", "[2001:db8::1]", "2001:db8::/64", "::ffff:192.0.2.1"} {
		d, repo, queue, spy := newTestDispatcher(1)
		repo.targets = []string{"192.0.2.1", target}
		id := uuid.New()
		repo.add(id)
		require.NoError(t, repo.QueueScan(t.Context(), id))
		d.DispatchPending(t.Context())
		require.ErrorContains(t, queue.runNext(t), "IPv6 targets are not supported")
		status, _ := repo.get(id)
		assert.Equal(t, db.ScanJobStatusFailed, status)
		assert.Contains(t, repo.errMsg[id], target)
		assert.Zero(t, spy.count())
	}
}
