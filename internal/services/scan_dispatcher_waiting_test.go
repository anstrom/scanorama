package services

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
)

// queueDepthGauge reads scanorama_scan_queue_depth.
func queueDepthGauge(t *testing.T) float64 {
	t.Helper()
	families, err := metrics.GetGlobalMetrics().GetRegistry().Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == "scanorama_scan_queue_depth" {
			return family.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatal("scan queue depth gauge not registered")
	return 0
}

func enqueueScans(t *testing.T, d *ScanDispatcher, repo *fakeDispatchRepo, n int) {
	t.Helper()
	for range n {
		id := uuid.New()
		repo.add(id)
		_, err := d.Enqueue(context.Background(), id)
		require.NoError(t, err)
	}
}

// TestScanDispatcher_WaitingJobs_CountsBacklog covers #1821: with 2 of 60
// scans running, 58 wait, although the in-memory queue holds only 2 of them.
func TestScanDispatcher_WaitingJobs_CountsBacklog(t *testing.T) {
	repo := newFakeDispatchRepo()
	queue := scanning.NewScanQueue(2, 100)
	release := make(chan struct{})
	d := NewScanDispatcher(repo, queue, nil, discardLogger()).WithRunner(blockingRunner(release))
	queue.Start(context.Background())
	t.Cleanup(queue.Stop)
	t.Cleanup(func() { close(release) })
	enqueueScans(t, d, repo, 60)
	waitingJobs := func() int {
		n, err := d.WaitingJobs(context.Background())
		require.NoError(t, err)
		return n
	}

	require.Eventually(t, func() bool {
		d.DispatchPending(context.Background())
		return queue.Stats().ActiveScans == 2 && queue.Stats().QueueDepth == 2 && waitingJobs() == 58
	}, 5*time.Second, time.Millisecond)

	d.updateDepthMetric(context.Background())
	assert.InDelta(t, 58, queueDepthGauge(t), 0)
}

// TestScanDispatcher_WaitingJobs_IncludesOtherJobs checks that queued jobs
// without a waiting scan, such as discovery, count once and dispatched scans
// are not counted twice.
func TestScanDispatcher_WaitingJobs_IncludesOtherJobs(t *testing.T) {
	d, repo, queue, _ := newTestDispatcher(4)
	queue.workers = 2
	enqueueScans(t, d, repo, 5)
	require.Len(t, queue.ids(), 2)
	require.NoError(t, queue.Submit(scanning.NewScanJob("discovery", nil, nil, nil, nil)))

	n, err := d.WaitingJobs(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 6, n)
}

func TestScanDispatcher_WaitingJobs_CountFails(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	enqueueScans(t, d, repo, 3)
	d.updateDepthMetric(context.Background())
	require.InDelta(t, 3, queueDepthGauge(t), 0)
	repo.countErr = stderrors.New("database is down")

	_, err := d.WaitingJobs(context.Background())
	require.ErrorIs(t, err, repo.countErr)

	d.updateDepthMetric(context.Background())
	assert.InDelta(t, 3, queueDepthGauge(t), 0, "the gauge keeps its last value")
}

func TestScanDispatcher_RunUpdatesDepthMetric(t *testing.T) {
	d, repo, _, _ := newTestDispatcher(1)
	d.WithInterval(time.Hour)
	metrics.GetGlobalMetrics().SetScanQueueDepth(0)
	enqueueScans(t, d, repo, 4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.Eventually(t, func() bool { return queueDepthGauge(t) == 4 }, 5*time.Second, time.Millisecond)

	enqueueScans(t, d, repo, 1)
	d.Notify()
	require.Eventually(t, func() bool { return queueDepthGauge(t) == 5 }, 5*time.Second, time.Millisecond)
}

// blockingRunner is a scan runner that runs until release is closed.
func blockingRunner(release <-chan struct{}) scanning.ScanJobExecutor {
	return func(ctx context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return &scanning.ScanResult{}, nil
	}
}
