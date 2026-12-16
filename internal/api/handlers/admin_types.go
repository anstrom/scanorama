// Package handlers - admin API types and request/response structures.
package handlers

import "time"

// WorkerStatusResponse represents worker pool status information.
type WorkerStatusResponse struct {
	TotalWorkers  int   `json:"total_workers"`
	ActiveWorkers int   `json:"active_workers"`
	IdleWorkers   int   `json:"idle_workers"`
	QueueSize     int   `json:"queue_size"`
	ProcessedJobs int64 `json:"processed_jobs"`
	// Jobs that failed with an error; stopped scans count in stopped_jobs instead.
	FailedJobs int64 `json:"failed_jobs"`
	// Scans stopped while they ran (POST /scans/{id}/stop).
	StoppedJobs    int64                  `json:"stopped_jobs"`
	AvgJobDuration time.Duration          `json:"avg_job_duration"`
	Workers        []WorkerInfo           `json:"workers"`
	Summary        map[string]interface{} `json:"summary"`
	Timestamp      time.Time              `json:"timestamp"`
}

// WorkerInfo represents individual worker information.
type WorkerInfo struct {
	ID            string        `json:"id"`
	Status        string        `json:"status"`
	CurrentJob    *JobInfo      `json:"current_job,omitempty"`
	JobsProcessed int64         `json:"jobs_processed"`
	JobsFailed    int64         `json:"jobs_failed"`
	JobsStopped   int64         `json:"jobs_stopped"`
	LastJobTime   *time.Time    `json:"last_job_time,omitempty"`
	StartTime     time.Time     `json:"start_time"`
	Uptime        time.Duration `json:"uptime"`
	MemoryUsage   int64         `json:"memory_usage_bytes"`
	CPUUsage      float64       `json:"cpu_usage_percent"`
	// jobs_failed / (jobs_processed + jobs_failed); stopped scans are left out.
	ErrorRate float64        `json:"error_rate"`
	Metrics   map[string]int `json:"metrics"`
}

// JobInfo represents current job information.
type JobInfo struct {
	ID        string        `json:"id"`
	Type      string        `json:"type"`
	Target    string        `json:"target,omitempty"`
	StartTime time.Time     `json:"start_time"`
	Duration  time.Duration `json:"duration"`
	Progress  float64       `json:"progress"`
}
