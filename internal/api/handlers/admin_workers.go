// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements worker management handler methods for the AdminHandler type.
package handlers

import (
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/scanning"
)

// Worker status constants.
const (
	workerStatusActive = "active"
	workerStatusIdle   = "idle"
)

// GetWorkerStatus handles GET /api/v1/admin/workers - get worker pool status.
func (h *AdminHandler) GetWorkerStatus(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Getting worker status", "request_id", requestID)

	var workers []WorkerInfo
	var totalProcessed int64
	var discoveriesCompleted int64
	var totalFailed int64
	var totalStopped int64
	var discoveriesStopped int64
	var queueSize int
	var avgJobDuration time.Duration

	if h.scanQueue != nil {
		stats := h.scanQueue.Stats()
		queueSize = stats.QueueDepth
		totalProcessed = stats.TotalCompleted
		discoveriesCompleted = stats.DiscoveriesCompleted
		totalFailed = stats.TotalFailed
		totalStopped = stats.TotalStopped
		discoveriesStopped = stats.DiscoveriesStopped
		avgJobDuration = stats.AvgJobDuration()

		snaps := h.scanQueue.Snapshot()
		workers = make([]WorkerInfo, len(snaps))
		for i := range snaps {
			workers[i] = workerInfoFromSnapshot(&snaps[i])
		}
	} else {
		workers = []WorkerInfo{}
	}

	if h.waiting != nil {
		waiting, err := h.waiting.WaitingJobs(r.Context())
		switch {
		case err == nil:
			queueSize = waiting
		case clientCanceled(r.Context(), err):
			handleDatabaseError(w, r, err, "count", "waiting scans", h.logger)
			return
		default:
			// The workers are in memory: report them with the jobs in the
			// queue, without the backlog in the database.
			h.logger.Error("Failed to count waiting scans",
				"request_id", requestID, "error", err, "cause", errorCause(err))
		}
	}

	activeCount := 0
	idleCount := 0
	for i := range workers {
		switch workers[i].Status {
		case workerStatusActive:
			activeCount++
		case workerStatusIdle:
			idleCount++
		}
	}

	var overallErrorRate float64
	if total := totalProcessed + totalFailed; total > 0 {
		overallErrorRate = float64(totalFailed) / float64(total)
	}

	response := WorkerStatusResponse{
		TotalWorkers:   len(workers),
		ActiveWorkers:  activeCount,
		IdleWorkers:    idleCount,
		QueueSize:      queueSize,
		ProcessedJobs:  totalProcessed,
		FailedJobs:     totalFailed,
		StoppedJobs:    totalStopped,
		AvgJobDuration: avgJobDuration,
		Workers:        workers,
		Summary: map[string]interface{}{
			"total_scans_completed":     totalProcessed - discoveriesCompleted,
			"total_scans_stopped":       totalStopped - discoveriesStopped,
			"total_discovery_completed": discoveriesCompleted,
			"overall_error_rate":        overallErrorRate,
		},
		Timestamp: time.Now().UTC(),
	}

	writeJSON(w, r, http.StatusOK, response)

	if h.metrics != nil {
		h.metrics.Counter("api_admin_worker_status_total", nil)
	}
}

// workerInfoFromSnapshot converts one worker's queue snapshot to its API form.
func workerInfoFromSnapshot(snap *scanning.WorkerSnapshot) WorkerInfo {
	info := WorkerInfo{
		ID:            snap.ID,
		Status:        snap.Status,
		JobsProcessed: snap.JobsDone,
		JobsFailed:    snap.JobsFailed,
		JobsStopped:   snap.JobsStopped,
		StartTime:     snap.WorkerStartedAt,
		Uptime:        time.Since(snap.WorkerStartedAt),
		Metrics: map[string]int{
			"scans_completed":     int(snap.JobsDone - snap.DiscoveriesDone),
			"discovery_completed": int(snap.DiscoveriesDone),
			"errors":              int(snap.JobsFailed),
			"scans_stopped":       int(snap.JobsStopped - snap.DiscoveriesStopped),
		},
	}

	// Stopped scans are a user action, not errors: they are left
	// out of the error rate.
	total := snap.JobsDone + snap.JobsFailed
	if total > 0 {
		info.ErrorRate = float64(snap.JobsFailed) / float64(total)
	}

	if !snap.LastJobAt.IsZero() {
		info.LastJobTime = &snap.LastJobAt
	}

	if snap.Status == workerStatusActive && snap.JobStartedAt != nil {
		info.CurrentJob = &JobInfo{
			ID:        snap.JobID,
			Type:      snap.JobType,
			Target:    snap.JobTarget,
			StartTime: *snap.JobStartedAt,
			Duration:  time.Since(*snap.JobStartedAt),
		}
	}

	return info
}
