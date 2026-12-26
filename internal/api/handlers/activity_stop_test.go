package handlers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// stopTestRepo is an in-memory scan repository for the scan dispatcher with
// the real repository's conditional transitions: CompleteScan only completes
// a running scan.
type stopTestRepo struct {
	mu     sync.Mutex
	status string
	errMsg *string
}

func (r *stopTestRepo) QueueScan(context.Context, uuid.UUID) error { return nil }

func (r *stopTestRepo) ListQueuedScanIDs(context.Context, int) ([]uuid.UUID, error) {
	return make([]uuid.UUID, 0), nil
}

func (r *stopTestRepo) CountQueuedScans(context.Context) (int, error) { return 0, nil }

func (r *stopTestRepo) GetScan(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &db.Scan{ID: id, Status: r.status, Targets: []string{"10.0.0.1"}, ErrorMessage: r.errMsg}, nil
}

func (r *stopTestRepo) transition(from, to string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != from {
		return errors.ErrConflictWithReason("scan", "scan is in state "+r.status)
	}
	r.status = to
	return nil
}

func (r *stopTestRepo) StartScan(context.Context, uuid.UUID) error {
	return r.transition(db.ScanJobStatusPending, db.ScanJobStatusRunning)
}

func (r *stopTestRepo) CompleteScan(context.Context, uuid.UUID) error {
	return r.transition(db.ScanJobStatusRunning, db.ScanJobStatusCompleted)
}

func (r *stopTestRepo) FailUnqueuedScans(context.Context, time.Time) (int64, error) { return 0, nil }

func (r *stopTestRepo) StopScan(_ context.Context, _ uuid.UUID, errMsg ...string) error {
	if err := r.transition(db.ScanJobStatusRunning, db.ScanJobStatusFailed); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	msg := "stopped by user"
	if len(errMsg) > 0 && errMsg[0] != "" {
		msg = errMsg[0]
	}
	r.errMsg = &msg
	return nil
}

// capturingQueue holds submitted jobs so the test can run them like a worker.
type capturingQueue struct{ jobs []scanning.Job }

func (q *capturingQueue) Submit(job scanning.Job) error {
	q.jobs = append(q.jobs, job)
	return nil
}

func (q *capturingQueue) Stats() scanning.QueueStats {
	return scanning.QueueStats{QueueDepth: len(q.jobs), MaxQueueSize: 1, MaxConcurrent: 1}
}

// TestActivityPublisher_StoppedScanIsNotReportedCompleted runs a dispatched
// scan that is stopped (POST /scans/{id}/stop) while nmap still runs. When
// the runner then finishes, the scan.completed webhook and scan_update
// message must carry the stored outcome, failed with its reason, and must not
// claim 100% progress or results.
func TestActivityPublisher_StoppedScanIsNotReportedCompleted(t *testing.T) {
	scanID := uuid.New()
	repo := &stopTestRepo{status: db.ScanJobStatusPending}
	queue := &capturingQueue{}
	runner := func(ctx context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		require.NoError(t, repo.StopScan(ctx, scanID)) // the user stops the scan mid-run
		return &scanning.ScanResult{Hosts: make([]scanning.Host, 1), Stats: scanning.HostStats{Up: 1}}, nil
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dispatcher := services.NewScanDispatcher(repo, queue, nil, logger).WithRunner(runner)
	_, err := dispatcher.Enqueue(context.Background(), scanID)
	require.NoError(t, err)
	require.Len(t, queue.jobs, 1)

	b := &recordingBroadcaster{}
	w := &recordingWebhooks{}
	p := newSyncPublisher(b).WithWebhooks(w)

	job := queue.jobs[0]
	p.JobStarted(job)
	p.JobFinished(job, job.Execute(context.Background()))

	assert.Equal(t, db.ScanJobStatusFailed, repo.status, "the runner finishing must not complete a stopped scan")
	require.Equal(t, []string{services.EventScanStarted, services.EventScanCompleted}, w.types())
	require.Len(t, b.scans, 2)
	assert.Same(t, b.scans[1], w.events[1].Payload, "the websocket and the webhook carry the same message")

	raw, err := json.Marshal(w.events[1].Payload)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.Equal(t, "failed", body["status"])
	assert.Equal(t, "scan stopped: stopped by user", body["error"])
	assert.InDelta(t, 0, body["progress"], 0)
	assert.NotContains(t, body, "results_count")
}
