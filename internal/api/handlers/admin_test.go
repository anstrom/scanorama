package handlers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/requestid"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
)

// Test helper functions

func createTestAdminHandler(t *testing.T) *AdminHandler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	registry := metrics.NewRegistry()

	return NewAdminHandler(logger, registry)
}

func createTestRequest(t *testing.T, path string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
	req.Header.Set("Content-Type", "application/json")
	ctx := requestid.NewContext(req.Context(), "test-request-id")

	return req.WithContext(ctx)
}

func executeRequest(t *testing.T, handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	handler(rr, req)
	return rr
}

func assertJSONResponse(t *testing.T, rr *httptest.ResponseRecorder, target interface{}) {
	t.Helper()

	assert.Equal(t, http.StatusOK, rr.Code, "unexpected status code")
	assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))

	if target != nil {
		err := json.NewDecoder(rr.Body).Decode(target)
		require.NoError(t, err, "failed to decode response body")
	}
}

// TestNewAdminHandler tests admin handler initialization
func TestNewAdminHandler(t *testing.T) {
	t.Run("initializes with all dependencies", func(t *testing.T) {
		logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		registry := metrics.NewRegistry()

		handler := NewAdminHandler(logger, registry)

		assert.NotNil(t, handler)
		assert.NotNil(t, handler.logger)
		assert.Equal(t, registry, handler.metrics)
		assert.NotNil(t, handler.validator)
	})
}

// newTestScanQueue creates a started ScanQueue backed by a no-op scan
// runner. t.Cleanup registers Stop so callers never need to defer it.
func newTestScanQueue(t *testing.T, workers, queueSize int) *scanning.ScanQueue {
	t.Helper()
	q := scanning.NewScanQueue(workers, queueSize)
	q.Start(context.Background())
	t.Cleanup(q.Stop)
	return q
}

// waitForWorkerStatus polls until fn returns true or the deadline is exceeded.
func waitForWorkerStatus(t *testing.T, h *AdminHandler, fn func(WorkerStatusResponse) bool) WorkerStatusResponse {
	t.Helper()
	deadline := time.After(3 * time.Second)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		req := createTestRequest(t, "/api/v1/admin/workers")
		rr := executeRequest(t, h.GetWorkerStatus, req)
		var resp WorkerStatusResponse
		if err := json.NewDecoder(rr.Body).Decode(&resp); err == nil && fn(resp) {
			return resp
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for expected worker status")
			return WorkerStatusResponse{}
		case <-ticker.C:
		}
	}
}

// TestGetWorkerStatus_NoQueue tests behavior when no scan queue is wired.
func TestGetWorkerStatus_NoQueue(t *testing.T) {
	t.Run("returns valid empty response", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		req := createTestRequest(t, "/api/v1/admin/workers")

		rr := executeRequest(t, handler.GetWorkerStatus, req)

		var response WorkerStatusResponse
		assertJSONResponse(t, rr, &response)

		assert.Equal(t, 0, response.TotalWorkers)
		assert.Equal(t, 0, response.ActiveWorkers)
		assert.Equal(t, 0, response.IdleWorkers)
		assert.NotNil(t, response.Workers, "Workers slice should be non-nil")
		assert.Empty(t, response.Workers)
		assert.False(t, response.Timestamp.IsZero())
	})

	t.Run("summary keys always present", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		req := createTestRequest(t, "/api/v1/admin/workers")

		rr := executeRequest(t, handler.GetWorkerStatus, req)

		var response WorkerStatusResponse
		assertJSONResponse(t, rr, &response)

		assert.Contains(t, response.Summary, "total_scans_completed")
		assert.Contains(t, response.Summary, "total_discovery_completed")
		assert.Contains(t, response.Summary, "overall_error_rate")
	})
}

// TestGetWorkerStatus tests behavior when a real scan queue is wired.
func TestGetWorkerStatus(t *testing.T) {
	t.Run("worker count matches queue size", func(t *testing.T) {
		q := newTestScanQueue(t, 3, 20)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.TotalWorkers == 3
		})

		assert.Equal(t, 3, resp.TotalWorkers)
		assert.Equal(t, len(resp.Workers), resp.TotalWorkers)
	})

	t.Run("all workers idle at startup", func(t *testing.T) {
		q := newTestScanQueue(t, 2, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.TotalWorkers == 2
		})

		assert.Equal(t, 2, resp.IdleWorkers)
		assert.Equal(t, 0, resp.ActiveWorkers)
		for _, w := range resp.Workers {
			assert.Equal(t, "idle", w.Status)
			assert.Nil(t, w.CurrentJob)
		}
	})

	t.Run("worker shows active with current job while scan runs", func(t *testing.T) {
		started := make(chan struct{})
		unblock := make(chan struct{})

		q := scanning.NewScanQueue(1, 10)
		q.Start(context.Background())
		t.Cleanup(q.Stop)

		handler := createTestAdminHandler(t).WithScanQueue(q)

		done := make(chan struct{})
		job := scanning.NewScanJob(
			"admin-test-active-1",
			&scanning.ScanConfig{Targets: []string{"10.0.0.1"}, Ports: "80", ScanType: "connect"},
			nil,
			func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
				close(started)
				<-unblock
				return &scanning.ScanResult{}, nil
			},
			func(_ *scanning.ScanResult, _ error) { close(done) },
		)
		require.NoError(t, q.Submit(job))

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not start the job in time")
		}

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.ActiveWorkers == 1
		})

		assert.Equal(t, 1, resp.ActiveWorkers)
		assert.Equal(t, 0, resp.IdleWorkers)
		require.Len(t, resp.Workers, 1)

		w := resp.Workers[0]
		assert.Equal(t, "active", w.Status)
		require.NotNil(t, w.CurrentJob)
		assert.Equal(t, "scan", w.CurrentJob.Type)
		assert.Equal(t, "10.0.0.1", w.CurrentJob.Target)

		close(unblock)
		<-done
	})

	t.Run("worker returns to idle after job completes", func(t *testing.T) {
		q := newTestScanQueue(t, 1, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		done := make(chan struct{})
		job := scanning.NewScanJob(
			"admin-test-idle-after-1",
			&scanning.ScanConfig{Targets: []string{"10.0.0.2"}, Ports: "80", ScanType: "connect"},
			nil,
			func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
				return &scanning.ScanResult{}, nil
			},
			func(_ *scanning.ScanResult, _ error) { close(done) },
		)
		require.NoError(t, q.Submit(job))
		<-done

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.IdleWorkers == 1
		})

		assert.Equal(t, 1, resp.IdleWorkers)
		assert.Equal(t, 0, resp.ActiveWorkers)
		assert.Nil(t, resp.Workers[0].CurrentJob)
	})

	t.Run("processed jobs counter increments", func(t *testing.T) {
		q := newTestScanQueue(t, 1, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		const jobs = 3
		var wg sync.WaitGroup
		for i := range jobs {
			wg.Add(1)
			job := scanning.NewScanJob(
				fmt.Sprintf("admin-test-count-%d", i),
				&scanning.ScanConfig{Targets: []string{"127.0.0.1"}, Ports: "80", ScanType: "connect"},
				nil,
				func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
					return &scanning.ScanResult{}, nil
				},
				func(_ *scanning.ScanResult, _ error) { wg.Done() },
			)
			require.NoError(t, q.Submit(job))
		}
		doneCh := make(chan struct{})
		go func() { wg.Wait(); close(doneCh) }()
		select {
		case <-doneCh:
		case <-time.After(5 * time.Second):
			t.Fatal("jobs did not complete in time")
		}

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.ProcessedJobs == jobs
		})

		assert.Equal(t, int64(jobs), resp.ProcessedJobs)
		assert.Equal(t, int64(0), resp.FailedJobs)
	})

	t.Run("reports the average job duration", func(t *testing.T) {
		q := newTestScanQueue(t, 1, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		const jobDuration = 20 * time.Millisecond
		done := make(chan struct{})
		job := scanning.NewScanJob(
			"admin-test-duration-1",
			&scanning.ScanConfig{Targets: []string{"127.0.0.1"}, Ports: "80", ScanType: "connect"},
			nil,
			func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
				time.Sleep(jobDuration)
				return &scanning.ScanResult{}, nil
			},
			func(_ *scanning.ScanResult, _ error) { close(done) },
		)
		require.NoError(t, q.Submit(job))
		<-done

		// The queue counts a finished job before it adds the job's time, so a
		// poll can see the job counted with no time yet: wait for both. The
		// time lands in one atomic add, so once it shows it is the whole run.
		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.ProcessedJobs == 1 && r.AvgJobDuration > 0
		})
		assert.GreaterOrEqual(t, resp.AvgJobDuration, jobDuration)
	})

	t.Run("workers carry no per-worker memory or CPU figures", func(t *testing.T) {
		q := newTestScanQueue(t, 1, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)
		waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool { return r.TotalWorkers == 1 })

		rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))
		var raw map[string]any
		require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
		assert.Contains(t, raw, "avg_job_duration")
		workers, ok := raw["workers"].([]any)
		require.True(t, ok)
		require.Len(t, workers, 1)
		worker, ok := workers[0].(map[string]any)
		require.True(t, ok)
		assert.NotContains(t, worker, "memory_usage_bytes")
		assert.NotContains(t, worker, "cpu_usage_percent")
	})

	t.Run("worker count consistency", func(t *testing.T) {
		q := newTestScanQueue(t, 4, 20)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.TotalWorkers == 4
		})

		assert.Equal(t, resp.TotalWorkers, len(resp.Workers))

		active, idle := 0, 0
		for _, w := range resp.Workers {
			switch w.Status {
			case "active":
				active++
			case "idle":
				idle++
			}
		}
		assert.Equal(t, resp.ActiveWorkers, active)
		assert.Equal(t, resp.IdleWorkers, idle)
	})

	t.Run("summary keys always present", func(t *testing.T) {
		q := newTestScanQueue(t, 2, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		req := createTestRequest(t, "/api/v1/admin/workers")
		rr := executeRequest(t, handler.GetWorkerStatus, req)

		var resp WorkerStatusResponse
		assertJSONResponse(t, rr, &resp)

		assert.Contains(t, resp.Summary, "total_scans_completed")
		assert.Contains(t, resp.Summary, "total_discovery_completed")
		assert.Contains(t, resp.Summary, "overall_error_rate")
	})

	t.Run("worker start times are set", func(t *testing.T) {
		q := newTestScanQueue(t, 2, 10)
		handler := createTestAdminHandler(t).WithScanQueue(q)

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.TotalWorkers == 2
		})

		for _, w := range resp.Workers {
			assert.False(t, w.StartTime.IsZero(), "StartTime should be set for worker %s", w.ID)
		}
	})

	t.Run("concurrent jobs across multiple workers", func(t *testing.T) {
		const numWorkers = 3
		var mu sync.Mutex
		started := make([]bool, numWorkers)
		unblock := make(chan struct{})

		q := scanning.NewScanQueue(numWorkers, 20)
		q.Start(context.Background())
		t.Cleanup(q.Stop)

		handler := createTestAdminHandler(t).WithScanQueue(q)

		var wg sync.WaitGroup
		for i := range numWorkers {
			wg.Add(1)
			job := scanning.NewScanJob(
				fmt.Sprintf("admin-concurrent-%d", i),
				&scanning.ScanConfig{Targets: []string{"10.0.0.1"}, Ports: "80", ScanType: "connect"},
				nil,
				func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
					mu.Lock()
					for i := range started {
						if !started[i] {
							started[i] = true
							break
						}
					}
					mu.Unlock()
					<-unblock
					return &scanning.ScanResult{}, nil
				},
				func(_ *scanning.ScanResult, _ error) { wg.Done() },
			)
			require.NoError(t, q.Submit(job))
		}

		resp := waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
			return r.ActiveWorkers == numWorkers
		})

		assert.Equal(t, numWorkers, resp.ActiveWorkers)
		assert.Equal(t, 0, resp.IdleWorkers)

		close(unblock)
		doneCh := make(chan struct{})
		go func() { wg.Wait(); close(doneCh) }()
		select {
		case <-doneCh:
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent jobs did not complete in time")
		}
	})
}

// TestGetLogs tests log retrieval endpoint.
func TestGetLogs(t *testing.T) {
	t.Run("returns 200 with empty data when ring buffer not wired", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		req := createTestRequest(t, "/api/v1/admin/logs")

		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("returns 200 with all filter combinations", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		paths := []string{
			"/api/v1/admin/logs?level=error",
			"/api/v1/admin/logs?component=scanner",
			"/api/v1/admin/logs?search=timeout",
			"/api/v1/admin/logs?page=1&page_size=50",
			"/api/v1/admin/logs?level=error&component=scanner&search=timeout",
		}
		for _, path := range paths {
			req := createTestRequest(t, path)
			rr := executeRequest(t, handler.GetLogs, req)
			assert.Equal(t, http.StatusOK, rr.Code, "path: %s", path)
		}
	})

	t.Run("returns 400 on bad pagination", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		req := createTestRequest(t, "/api/v1/admin/logs?page=invalid")

		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("ignores invalid time format in since/until", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		req := createTestRequest(t, "/api/v1/admin/logs?since=invalid-time")

		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("returns 200 with time range filters", func(t *testing.T) {
		handler := createTestAdminHandler(t)

		since := time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
		until := time.Now().Format(time.RFC3339)

		path := fmt.Sprintf("/api/v1/admin/logs?since=%s&until=%s", since, until)
		req := createTestRequest(t, path)

		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("returns log entries from ring buffer", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		rb := logging.NewRingBuffer(10)
		rb.Append(logging.LogEntry{
			Time:    time.Now(),
			Level:   "info",
			Message: "test message",
		})
		handler = handler.WithRingBuffer(rb)

		req := createTestRequest(t, "/api/v1/admin/logs")
		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Data []logging.LogEntry `json:"data"`
		}
		err := json.Unmarshal(rr.Body.Bytes(), &resp)
		assert.NoError(t, err)
		assert.Len(t, resp.Data, 1)
		assert.Equal(t, "test message", resp.Data[0].Message)
	})

	t.Run("level filter hides entries below minimum level", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		rb := logging.NewRingBuffer(10)
		rb.Append(logging.LogEntry{Time: time.Now(), Level: "debug", Message: "debug msg"})
		rb.Append(logging.LogEntry{Time: time.Now(), Level: "info", Message: "info msg"})
		rb.Append(logging.LogEntry{Time: time.Now(), Level: "error", Message: "error msg"})
		handler = handler.WithRingBuffer(rb)

		req := createTestRequest(t, "/api/v1/admin/logs?level=error")
		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Data []logging.LogEntry `json:"data"`
		}
		err := json.Unmarshal(rr.Body.Bytes(), &resp)
		assert.NoError(t, err)
		assert.Len(t, resp.Data, 1)
		assert.Equal(t, "error msg", resp.Data[0].Message)
	})

	t.Run("levels keeps entries at exactly those levels", func(t *testing.T) {
		rb := logging.NewRingBuffer(10)
		for _, level := range []string{"debug", "info", "warn", "error"} {
			rb.Append(logging.LogEntry{Time: time.Now(), Level: level, Message: level + " msg"})
		}
		handler := createTestAdminHandler(t).WithRingBuffer(rb)

		req := createTestRequest(t, "/api/v1/admin/logs?levels=info&levels=ERROR")
		rr := executeRequest(t, handler.GetLogs, req)

		require.Equal(t, http.StatusOK, rr.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &raw))
		data := raw["data"].([]any)
		require.Len(t, data, 2)
		assert.Equal(t, "error msg", data[0].(map[string]any)["message"])
		assert.Equal(t, "info msg", data[1].(map[string]any)["message"])
		assert.EqualValues(t, 2, raw["pagination"].(map[string]any)["total_items"])
	})

	t.Run("returns 400 on an unknown level in levels", func(t *testing.T) {
		req := createTestRequest(t, "/api/v1/admin/logs?levels=info&levels=loud")

		rr := executeRequest(t, createTestAdminHandler(t).GetLogs, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "invalid levels parameter")
	})

	t.Run("pagination metadata is correct", func(t *testing.T) {
		handler := createTestAdminHandler(t)
		rb := logging.NewRingBuffer(10)
		for i := 0; i < 5; i++ {
			rb.Append(logging.LogEntry{Time: time.Now(), Level: "info", Message: "msg"})
		}
		handler = handler.WithRingBuffer(rb)

		req := createTestRequest(t, "/api/v1/admin/logs?page=1&page_size=2")
		rr := executeRequest(t, handler.GetLogs, req)

		assert.Equal(t, http.StatusOK, rr.Code)

		var resp LogsResponse
		err := json.Unmarshal(rr.Body.Bytes(), &resp)
		assert.NoError(t, err)
		assert.Len(t, resp.Data, 2)
		assert.Equal(t, 5, resp.Pagination.TotalItems)
		assert.Equal(t, 3, resp.Pagination.TotalPages)
	})
}

// errJob is a queue job that returns err. Its type is scan unless jobType is set.
type errJob struct {
	id      string
	jobType string
	err     error
}

func (j *errJob) ID() string                    { return j.id }
func (j *errJob) Type() string                  { return cmp.Or(j.jobType, scanning.JobTypeScan) }
func (*errJob) Target() string                  { return "10.0.0.1" }
func (j *errJob) Execute(context.Context) error { return j.err }

// TestGetWorkerStatus_DiscoveriesAreNotScans checks that completed discovery
// jobs are reported as discoveries, not as scans (#1830).
func TestGetWorkerStatus_DiscoveriesAreNotScans(t *testing.T) {
	q := newTestScanQueue(t, 1, 10)
	handler := createTestAdminHandler(t).WithScanQueue(q)
	require.NoError(t, q.Submit(&errJob{id: "discovery", jobType: scanning.JobTypeDiscovery}))
	require.NoError(t, q.Submit(&errJob{id: "scan-1"}))
	require.NoError(t, q.Submit(&errJob{id: "scan-2"}))
	waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool { return r.ProcessedJobs == 3 })

	rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
	assert.InDelta(t, 3, raw["processed_jobs"], 0)
	summary := raw["summary"].(map[string]any)
	assert.InDelta(t, 2, summary["total_scans_completed"], 0)
	assert.InDelta(t, 1, summary["total_discovery_completed"], 0)
	worker := raw["workers"].([]any)[0].(map[string]any)
	assert.InDelta(t, 3, worker["jobs_processed"], 0)
	workerMetrics := worker["metrics"].(map[string]any)
	assert.InDelta(t, 2, workerMetrics["scans_completed"], 0)
	assert.InDelta(t, 1, workerMetrics["discovery_completed"], 0)
}

// TestGetWorkerStatus_StoppedScansAreNotErrors checks that a scan stopped
// while it ran is reported as stopped and left out of the error counts.
func TestGetWorkerStatus_StoppedScansAreNotErrors(t *testing.T) {
	q := newTestScanQueue(t, 1, 10)
	handler := createTestAdminHandler(t).WithScanQueue(q)
	stopErr := fmt.Errorf("%w: stopped by user", scanning.ErrScanStopped)
	require.NoError(t, q.Submit(&errJob{id: "stopped", err: stopErr}))
	require.NoError(t, q.Submit(&errJob{id: "failed", err: fmt.Errorf("nmap exited with status 1")}))
	waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool {
		return r.StoppedJobs+r.FailedJobs == 2
	})

	rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
	assert.InDelta(t, 1, raw["stopped_jobs"], 0)
	assert.InDelta(t, 1, raw["failed_jobs"], 0)
	summary := raw["summary"].(map[string]any)
	assert.InDelta(t, 1, summary["total_scans_stopped"], 0)
	assert.InDelta(t, 1, summary["overall_error_rate"], 0, "the stop is not counted as an error or a job")
	worker := raw["workers"].([]any)[0].(map[string]any)
	assert.InDelta(t, 1, worker["jobs_stopped"], 0)
	assert.InDelta(t, 1, worker["jobs_failed"], 0)
	assert.InDelta(t, 1, worker["error_rate"], 0)
	assert.InDelta(t, 1, worker["metrics"].(map[string]any)["scans_stopped"], 0)
}

// stubWaitingJobs is a waitingJobCounter with a fixed answer.
type stubWaitingJobs struct {
	n   int
	err error
}

func (s stubWaitingJobs) WaitingJobs(context.Context) (int, error) { return s.n, s.err }

// TestGetWorkerStatus_QueueSizeCountsBacklog checks that queue_size counts
// the scans waiting in the database, not only the in-memory queue (#1821).
func TestGetWorkerStatus_QueueSizeCountsBacklog(t *testing.T) {
	handler := createTestAdminHandler(t).
		WithScanQueue(newTestScanQueue(t, 2, 10)).
		WithWaitingJobs(stubWaitingJobs{n: 58})

	rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))

	require.Equal(t, http.StatusOK, rr.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
	assert.InDelta(t, 58, raw["queue_size"], 0)
	assert.InDelta(t, 2, raw["total_workers"], 0)
}

// The workers do not depend on the database, so a failed count must not hide
// them; queue_size is then the in-memory queue.
func TestGetWorkerStatus_WaitingCountFails(t *testing.T) {
	handler := createTestAdminHandler(t).
		WithScanQueue(newTestScanQueue(t, 2, 10)).
		WithWaitingJobs(stubWaitingJobs{err: fmt.Errorf("database is down")})

	rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))

	require.Equal(t, http.StatusOK, rr.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
	assert.InDelta(t, 2, raw["total_workers"], 0)
	assert.Len(t, raw["workers"], 2)
	assert.InDelta(t, 0, raw["queue_size"], 0)
}

func TestGetWorkerStatus_ClientGoneDuringCount(t *testing.T) {
	handler := createTestAdminHandler(t).
		WithScanQueue(newTestScanQueue(t, 1, 10)).
		WithWaitingJobs(stubWaitingJobs{err: context.Canceled})
	req := createTestRequest(t, "/api/v1/admin/workers")
	ctx, cancel := context.WithCancel(req.Context())
	cancel()

	rr := executeRequest(t, handler.GetWorkerStatus, req.WithContext(ctx))

	assert.Equal(t, statusClientClosedRequest, rr.Code)
	assert.Empty(t, rr.Body.String())
}

// A discovery a user stopped is a stopped job, but not a stopped scan.
func TestGetWorkerStatus_StoppedDiscoveriesAreNotScans(t *testing.T) {
	q := newTestScanQueue(t, 1, 10)
	handler := createTestAdminHandler(t).WithScanQueue(q)
	require.NoError(t, q.Submit(&errJob{id: "scan", err: scanning.ErrScanStopped}))
	require.NoError(t, q.Submit(&errJob{
		id: "discovery", jobType: scanning.JobTypeDiscovery, err: errDiscoveryStoppedByUser,
	}))
	waitForWorkerStatus(t, handler, func(r WorkerStatusResponse) bool { return r.StoppedJobs == 2 })

	rr := executeRequest(t, handler.GetWorkerStatus, createTestRequest(t, "/api/v1/admin/workers"))
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))
	assert.InDelta(t, 2, raw["stopped_jobs"], 0)
	assert.InDelta(t, 0, raw["failed_jobs"], 0)
	assert.InDelta(t, 1, raw["summary"].(map[string]any)["total_scans_stopped"], 0)
	worker := raw["workers"].([]any)[0].(map[string]any)
	assert.InDelta(t, 2, worker["jobs_stopped"], 0)
	assert.InDelta(t, 1, worker["metrics"].(map[string]any)["scans_stopped"], 0)
}
