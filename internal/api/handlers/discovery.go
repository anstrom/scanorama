// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements discovery job management endpoints including CRUD operations,
// discovery execution control, and results retrieval.
package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// Validation constants.
const (
	maxDiscoveryNameLength  = 255
	maxDescriptionLength    = 255
	maxPortsStringLength    = 50
	maxValidationErrors     = 100
	discoveryStatusComplete = "completed"

	// Reasons recorded on a discovery job that ends without running to the end.
	discoveryStoppedByUser       = db.DiscoveryStoppedByUser
	errDiscoveryQueueUnavailable = "job queue unavailable"
)

// Progress estimation constants.
// These mirror the engine's timeout formula so the handler can derive a
// realistic expected duration from the network size alone, without needing a
// separate DB column.
const (
	progressMinTimeout            = 30 * time.Second
	progressMaxTimeout            = 300 * time.Second
	progressBaseTimeout           = 60 * time.Second
	progressTimeoutMultiplierBase = 6.0
	progressTimeoutMultiplierStep = 2.0
	progressTimeoutMultiplierMax  = 50.0
	progressTimeoutDivisor        = 100.0
	// Cap displayed progress at 99% while running so it never shows 100 before
	// the status actually flips to "completed".
	progressRunningCap = 99.0
	// progressPercentScale converts a 0–1 fraction to a 0–100 percentage.
	progressPercentScale = 100.0

	// countUsableHosts constants — mirror the engine's generateTargetsFromCIDR rules.
	maxHostBits     = 24    // host-bits above this are clamped to maxUsableHosts
	maxUsableHosts  = 10000 // matches the engine's default maxHosts cap
	minPointToPoint = 31    // /31 and /32 are treated as point-to-point / single-host
)

// DiscoveryHandler handles discovery-related API endpoints.
type DiscoveryHandler struct {
	database  DiscoveryStore
	names     *services.HostNamer
	logger    *slog.Logger
	metrics   *metrics.Registry
	engine    *discovery.Engine
	importer  DiscoveryImporter
	scanQueue *scanning.ScanQueue
	runs      *discovery.Runs
}

// NewDiscoveryHandler creates a new discovery handler.
func NewDiscoveryHandler(
	database DiscoveryStore, logger *slog.Logger, metricsManager *metrics.Registry,
) *DiscoveryHandler {
	return &DiscoveryHandler{
		database: database,
		logger:   logger.With("handler", "discovery"),
		metrics:  metricsManager,
		runs:     &discovery.Runs{},
	}
}

// Runs returns the registry of discovery runs this handler can stop. Share
// it with the NetworkHandler (WithDiscoveryRuns) so runs started from a
// network can be stopped too.
func (h *DiscoveryHandler) Runs() *discovery.Runs {
	return h.runs
}

// WithEngine sets the discovery engine used to actually execute nmap scans when
// a job is started via the API. Without an engine, StartDiscovery only flips
// the DB status row and no scan is performed. The engine also stores the
// sweeps other machines send, unless WithImporter has set what does.
func (h *DiscoveryHandler) WithEngine(e *discovery.Engine) *DiscoveryHandler {
	h.engine = e
	if e != nil {
		h.runs = e.Runs()
	}
	if e != nil && h.importer == nil {
		h.importer = e
	}
	return h
}

// WithScanQueue sets the worker pool used to execute discovery jobs.
// When set, StartDiscovery submits a discoveryJob to the queue instead of
// spawning an unbounded goroutine.
func (h *DiscoveryHandler) WithScanQueue(q *scanning.ScanQueue) *DiscoveryHandler {
	h.scanQueue = q
	return h
}

// What Execute returns for a run whose job was ended by someone else. Both wrap
// scanning.ErrScanStopped, so the queue counts a stop and not a failure.
var (
	errDiscoveryStoppedByUser = fmt.Errorf("%w: %s", scanning.ErrScanStopped, discoveryStoppedByUser)
	errDiscoveryEnded         = fmt.Errorf("%w: discovery job is no longer running", scanning.ErrScanStopped)
)

// discoveryJob implements scanning.Job for nmap host-discovery operations.
// It is created by StartDiscovery and submitted to the shared ScanQueue so
// that discovery work appears alongside scan work in the admin worker view.
type discoveryJob struct {
	id        string
	jobID     uuid.UUID
	network   string
	method    string
	engine    *discovery.Engine
	database  DiscoveryStore
	logger    *slog.Logger
	cancelCtx context.Context // canceled by StopDiscovery for per-job stop
	cleanup   func()          // removes the cancel func from the handler's map
	// hostsFound is set by a successful Execute and read afterwards on the
	// same worker goroutine by the queue's JobObserver (ActivityPublisher).
	hostsFound int
}

// ID implements scanning.Job.
func (j *discoveryJob) ID() string { return j.id }

// Type implements scanning.Job.
func (j *discoveryJob) Type() string { return scanning.JobTypeDiscovery }

// Target implements scanning.Job.
func (j *discoveryJob) Target() string { return j.network }

// Execute implements scanning.Job. It runs the nmap discovery scan, updates
// the DB on completion or failure, and calls cleanup when done. A run whose
// job a user stopped, or that otherwise is no longer running, returns an error
// that wraps scanning.ErrScanStopped and leaves the row alone.
func (j *discoveryJob) Execute(workerCtx context.Context) error {
	defer j.cleanup()

	// Stopped while it waited in the queue: probe nothing.
	if j.cancelCtx.Err() != nil {
		j.logger.Info("Discovery job stopped by user before its run", "job_id", j.jobID)
		return errDiscoveryStoppedByUser
	}

	// Derive a context that honors both worker shutdown and per-job stop.
	ctx, cancel := context.WithCancel(workerCtx)
	defer cancel()
	stop := context.AfterFunc(j.cancelCtx, cancel)
	defer stop()

	cfg := &discovery.Config{
		Network:  j.network,
		Method:   j.method,
		MaxHosts: 10000,
	}

	j.logger.Info("Executing discovery",
		"job_id", j.jobID, "network", cfg.Network, "method", cfg.Method)

	summary, err := j.engine.ScanNetwork(ctx, cfg, j.jobID)

	// A user stop has already ended the row as failed with "stopped by
	// user" before canceling: leave it, whatever the run returned (a dns
	// sweep returns its partial results without an error).
	if j.cancelCtx.Err() != nil {
		j.logger.Info("Discovery job stopped by user", "job_id", j.jobID)
		return errDiscoveryStoppedByUser
	}
	// Stopped or deleted before the run began, with nothing yet to cancel.
	if stderrors.Is(err, discovery.ErrJobNotRunning) {
		j.logger.Info("Discovery job ended before its run began", "job_id", j.jobID)
		return errDiscoveryEnded
	}

	dbCtx := context.Background()
	if err != nil {
		j.logger.Error("Discovery execution failed", "job_id", j.jobID, "error", err)
		if stopErr := j.database.StopDiscoveryJob(dbCtx, j.jobID, err.Error()); stopErr != nil {
			// A stop can end the row before it cancels the run.
			if apierrors.IsNotFound(stopErr) {
				return errDiscoveryEnded
			}
			j.logger.Error("Failed to mark discovery job as failed",
				"job_id", j.jobID, "error", stopErr)
		}
		return err
	}

	completed := db.DiscoveryJobStatusCompleted
	now := time.Now().UTC()
	hostsFound := summary.HostsFound
	if _, updateErr := j.database.UpdateDiscoveryJob(dbCtx, j.jobID, db.UpdateDiscoveryJobInput{
		Status:          &completed,
		CompletedAt:     &now,
		HostsDiscovered: &hostsFound,
		HostsResponsive: &hostsFound,
		Unprivileged:    &summary.Unprivileged,
		OnlyIfRunning:   true,
	}); updateErr != nil {
		if apierrors.IsNotFound(updateErr) {
			j.logger.Info("Discovery job ended before its results were recorded", "job_id", j.jobID)
			return errDiscoveryEnded
		}
		j.logger.Error("Failed to mark discovery job as completed",
			"job_id", j.jobID, "error", updateErr)
		return updateErr
	}

	j.hostsFound = hostsFound
	j.logger.Info("Discovery job finished", "job_id", j.jobID, "hosts_found", hostsFound)
	return nil
}

// DiscoveryRequest represents a discovery job creation request.
type DiscoveryRequest struct {
	// Name is accepted and ignored: discovery jobs have no name.
	Name string `json:"name,omitempty" validate:"max=255"`
	// Networks holds the one network to discover, as a CIDR or a single IP.
	// More than one entry is rejected with 400.
	Networks []string `json:"networks" validate:"required,min=1,max=1"`
	// Method is the discovery method: ping, tcp, arp, icmp or dns. tcp_connect
	// is accepted as an alias for tcp and stored as tcp.
	//nolint:lll // struct tags
	Method string `json:"method" validate:"required,oneof=ping tcp arp icmp dns tcp_connect" enums:"ping,tcp,arp,icmp,dns,tcp_connect"`
	// NetworkID links the job to a saved network.
	NetworkID *uuid.UUID `json:"network_id,omitempty"`
}

// DiscoveryResponse represents a discovery job response.
type DiscoveryResponse struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Networks []string  `json:"networks"`
	// NetworkID is the saved network the job belongs to; omitted when none.
	NetworkID  *uuid.UUID `json:"network_id,omitempty"`
	Method     string     `json:"method" enums:"ping,tcp,arp,icmp,dns"`
	Enabled    bool       `json:"enabled"`
	Status     string     `json:"status" enums:"pending,running,completed,failed"`
	Progress   float64    `json:"progress"`
	HostsFound int        `json:"hosts_found"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	// CompletedAt is when the job finished; omitted while it runs.
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	// LastError says why a failed job failed: the run's error, "stopped by
	// user", or "interrupted by server restart".
	LastError string `json:"last_error,omitempty"`
	// Unprivileged is true when nmap ran without raw sockets: the run sent
	// TCP connect probes only, no ICMP or ARP, and collected no MAC addresses.
	Unprivileged bool `json:"unprivileged"`
	// Remote is true when another machine ran the sweep with its own nmap
	// and sent its report (scanorama discover --local).
	Remote    bool      `json:"remote"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListDiscoveryJobs handles GET /api/v1/discovery - list discovery jobs with filtering and pagination.
//
//	@Summary	List discovery jobs
//	@Description	Get paginated list of discovery jobs
//	@Tags	Discovery
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	status query string false "Filter by status" Enums(pending,running,completed,failed)
//	@Param	method query string false "Filter by discovery method"
//	@Param	unresolved query bool false "Only discoveries that failed in the last 24 hours, without those a user stopped and those that a later completed discovery of the same network made up for" default(false)
//	@Success	200 {object} PaginatedResponse{data=[]DiscoveryResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery [get]
//	@ID	listDiscoveryJobs
func (h *DiscoveryHandler) ListDiscoveryJobs(w http.ResponseWriter, r *http.Request) {
	switch status := r.URL.Query().Get("status"); status {
	case "", db.DiscoveryJobStatusPending, db.DiscoveryJobStatusRunning,
		db.DiscoveryJobStatusCompleted, db.DiscoveryJobStatusFailed:
	default:
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("unknown status %q: must be one of pending, running, completed, failed", status))
		return
	}
	if err := validateBoolParam(r, "unresolved"); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	listOp := &ListOperation[*db.DiscoveryJob, db.DiscoveryFilters]{
		EntityType: "discovery jobs",
		MetricName: "api_discovery_jobs_listed_total",
		Logger:     h.logger,
		Metrics:    h.metrics,
		GetFilters: h.getDiscoveryFilters,
		ListFromDB: h.database.ListDiscoveryJobs,
		ToResponse: func(job *db.DiscoveryJob) interface{} {
			return h.discoveryToResponse(job)
		},
	}
	listOp.Execute(w, r)
}

// CreateDiscoveryJob handles POST /api/v1/discovery - create a new discovery job.
//
//	@Summary	Create discovery job
//	@Description	Create a new network discovery job
//	@Tags	Discovery
//	@Accept	json
//	@Produce	json
//	@Param	discovery body DiscoveryRequest true "Discovery job configuration"
//	@Success	201 {object} DiscoveryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse "network_id names no network"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery [post]
//	@ID	createDiscoveryJob
func (h *DiscoveryHandler) CreateDiscoveryJob(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Creating discovery job", "request_id", requestID)

	// Parse request body
	var req DiscoveryRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Validate request
	if err := h.validateDiscoveryRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Create discovery job in database
	job, err := h.database.CreateDiscoveryJob(r.Context(), h.requestToCreateDiscovery(&req))
	if err != nil {
		// A network_id naming no network is a 404 for that network, not
		// for the job; a CIDR mismatch is a 400 (CodeValidation).
		if apierrors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleDatabaseError(w, r, err, "create", "discovery job", h.logger)
		return
	}

	response := h.discoveryToResponse(job)

	h.logger.Info("Discovery job created successfully",
		"request_id", requestID,
		"job_id", response.ID,
		"job_name", response.Name)

	writeJSON(w, r, http.StatusCreated, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_discovery_jobs_created_total", nil)
	}
}

// GetDiscoveryJob handles GET /api/v1/discovery/{id} - get a discovery job.
//
//	@Summary	Get discovery job
//	@Description	Get discovery job details by ID
//	@Tags	Discovery
//	@Produce	json
//	@Param	discoveryId path string true "Discovery Job ID" format(uuid)
//	@Success	200 {object} DiscoveryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery/{discoveryId} [get]
//	@ID	getDiscoveryJob
func (h *DiscoveryHandler) GetDiscoveryJob(w http.ResponseWriter, r *http.Request) {
	jobID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.DiscoveryJob]{
		EntityType: "discovery job",
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteGet(w, r, jobID,
		h.database.GetDiscoveryJob,
		func(job *db.DiscoveryJob) interface{} {
			return h.discoveryToResponse(job)
		},
		"api_discovery_jobs_retrieved_total")
}

// WithHostNames sets what resolves the display names of the hosts in a diff.
func (h *DiscoveryHandler) WithHostNames(names *services.HostNamer) *DiscoveryHandler {
	h.names = names
	return h
}

// nameDiffHosts sets the display names of the hosts in the lists of one diff.
func (h *DiscoveryHandler) nameDiffHosts(ctx context.Context, lists ...[]db.DiffHost) error {
	var named []services.NamedHost
	for _, hosts := range lists {
		for i := range hosts {
			row := &hosts[i]
			named = append(named, services.NamedHost{ID: row.ID, IPAddress: row.IPAddress, Name: &row.HostName})
		}
	}
	return h.names.SetNames(ctx, named)
}

// GetDiscoveryDiff handles GET /api/v1/discovery/{id}/diff
//
//	@Summary	List what a discovery run changed
//	@Description	Returns the hosts that appeared, disappeared or changed since the previous run on the same
//	@Description	network.
//	@Tags	Discovery
//	@Produce	json
//	@Param	discoveryId path string true "Discovery job ID" format(uuid)
//	@Success	200 {object} db.DiscoveryDiff
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery/{discoveryId}/diff [get]
//	@ID	getDiscoveryDiff
func (h *DiscoveryHandler) GetDiscoveryDiff(w http.ResponseWriter, r *http.Request) {
	jobID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	diff, err := h.database.GetDiscoveryDiff(r.Context(), jobID)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "discovery diff", h.logger)
		return
	}
	if err := h.nameDiffHosts(r.Context(), diff.NewHosts, diff.GoneHosts, diff.ChangedHosts); err != nil {
		handleDatabaseError(w, r, err, "name the hosts of", "discovery diff", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, diff)
}

// GetDiscoveryCompare handles GET /api/v1/discovery/compare?run_a={id}&run_b={id}
// It compares two discovery runs and returns which hosts are new, gone, or changed.
//
//	@Summary	Compare two discovery runs
//	@Description	Returns the hosts that differ between two runs. Returns 422 when the runs are for
//	@Description	different networks.
//	@Tags	Discovery
//	@Produce	json
//	@Param	run_a query string true "First discovery job ID" format(uuid)
//	@Param	run_b query string true "Second discovery job ID" format(uuid)
//	@Success	200 {object} db.DiscoveryCompareDiff
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	422 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery/compare [get]
//	@ID	compareDiscoveryRuns
func (h *DiscoveryHandler) GetDiscoveryCompare(w http.ResponseWriter, r *http.Request) {
	runAStr := r.URL.Query().Get("run_a")
	runBStr := r.URL.Query().Get("run_b")
	if runAStr == "" || runBStr == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("run_a and run_b query parameters are required"))
		return
	}
	runA, err := uuid.Parse(runAStr)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid run_a: must be a valid UUID"))
		return
	}
	runB, err := uuid.Parse(runBStr)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid run_b: must be a valid UUID"))
		return
	}
	diff, err := h.database.CompareDiscoveryRuns(r.Context(), runA, runB)
	if err != nil {
		if strings.Contains(err.Error(), "cannot compare runs on different networks") {
			writeError(w, r, http.StatusUnprocessableEntity, err)
			return
		}
		handleDatabaseError(w, r, err, "compare", "discovery runs", h.logger)
		return
	}
	if err := h.nameDiffHosts(r.Context(), diff.NewHosts, diff.GoneHosts, diff.ChangedHosts); err != nil {
		handleDatabaseError(w, r, err, "name the hosts of", "discovery comparison", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, diff)
}

// StartDiscovery handles POST /api/v1/discovery/{id}/start - start a discovery job.
//
//	@Summary	Start discovery
//	@Description	Start a pending discovery job. Returns 409 when the job is in another status (running,
//	@Description	completed, or failed, which includes stopped) or when its network already has a running
//	@Description	discovery job, and 400 when its network is larger than /16.
//	@Tags	Discovery
//	@Produce	json
//	@Param	discoveryId path string true "Discovery Job ID" format(uuid)
//	@Success	200 {object} DiscoveryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery/{discoveryId}/start [post]
//	@ID	startDiscovery
func (h *DiscoveryHandler) StartDiscovery(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	jobID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Load the job so we can read its network/method and check its current status.
	job, err := h.database.GetDiscoveryJob(r.Context(), jobID)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "discovery job", h.logger)
		return
	}

	if job.Status == db.DiscoveryJobStatusRunning {
		writeError(w, r, http.StatusConflict, fmt.Errorf("discovery job is already running"))
		return
	}
	if job.Status == db.DiscoveryJobStatusCompleted {
		writeError(w, r, http.StatusConflict, fmt.Errorf("discovery job has already completed"))
		return
	}
	// Say that a job cannot be started before judging what it would do.
	// StartDiscoveryJob checks again, for a job that changes meanwhile.
	if job.Status != db.DiscoveryJobStatusPending {
		writeError(w, r, http.StatusConflict, fmt.Errorf(
			"discovery job is in state %q, expected %q", job.Status, db.DiscoveryJobStatusPending))
		return
	}
	// A job created before the size limit was checked at create time.
	if err := discovery.ValidateNetworkSize(job.Network.IPNet); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Flip the DB row to "running". The engine records started_at when the run begins.
	if err := h.database.StartDiscoveryJob(r.Context(), jobID); err != nil {
		if stderrors.Is(err, db.ErrDiscoveryAlreadyRunning) {
			writeError(w, r, http.StatusConflict, fmt.Errorf(
				"network %s already has a discovery job running; wait for it to finish or stop it", job.Network))
			return
		}
		handleDatabaseError(w, r, err, "start", "discovery job", h.logger)
		return
	}

	// If an engine is configured, launch the nmap scan in a goroutine.
	if h.engine != nil {
		ctx, done := h.runs.Register(jobID)

		djob := &discoveryJob{
			id:        jobID.String(),
			jobID:     jobID,
			network:   job.Network.String(),
			method:    job.Method,
			engine:    h.engine,
			database:  h.database,
			logger:    h.logger,
			cancelCtx: ctx,
			cleanup:   done,
		}

		if err := h.submitDiscoveryJob(r.Context(), djob); err != nil {
			h.logger.Error("Failed to submit discovery job to queue",
				"request_id", requestID, "job_id", jobID, "error", err)
			done()
			writeError(w, r, http.StatusServiceUnavailable, err)
			return
		}
	} else {
		h.logger.Warn("No discovery engine configured — job status set to running but no scan will execute",
			"request_id", requestID, "job_id", jobID)
	}

	// Return the updated job.
	updated, err := h.database.GetDiscoveryJob(r.Context(), jobID)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to retrieve updated job", "job_id", jobID)
		return
	}

	writeJSON(w, r, http.StatusOK, h.discoveryToResponse(updated))

	if h.metrics != nil {
		h.metrics.Counter("api_discovery_jobs_started_total", nil)
	}

	h.logger.Info("Discovery job started", "request_id", requestID, "job_id", jobID)
}

// submitDiscoveryJob routes djob to the scan queue if one is configured, or
// falls back to a bare goroutine. On queue-submission failure it reverts the
// DB row and returns an error; the caller is responsible for canceling the
// per-job context and writing the HTTP response.
func (h *DiscoveryHandler) submitDiscoveryJob(ctx context.Context, djob *discoveryJob) error {
	if h.scanQueue == nil {
		// Fallback: no queue configured, run in an unbounded goroutine.
		go func() {
			err := djob.Execute(djob.cancelCtx)
			if err != nil && !stderrors.Is(err, scanning.ErrScanStopped) {
				h.logger.Error("Discovery goroutine failed", "job_id", djob.jobID, "error", err)
			}
		}()
		return nil
	}
	if err := h.scanQueue.Submit(djob); err != nil {
		if stopErr := h.database.StopDiscoveryJob(ctx, djob.jobID, errDiscoveryQueueUnavailable); stopErr != nil {
			h.logger.Error("Failed to revert discovery job status", "job_id", djob.jobID, "error", stopErr)
		}
		return fmt.Errorf("job queue unavailable, please try again later")
	}
	return nil
}

// StopDiscovery handles POST /api/v1/discovery/{id}/stop - stop a running discovery job.
//
//	@Summary	Stop discovery
//	@Description	Stop a running discovery job. Returns 409 when the job exists but is not running.
//	@Tags	Discovery
//	@Produce	json
//	@Param	discoveryId path string true "Discovery Job ID" format(uuid)
//	@Success	200 {object} JobStoppedResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/discovery/{discoveryId}/stop [post]
//	@ID	stopDiscovery
func (h *DiscoveryHandler) StopDiscovery(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	jobID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// End the row first, then cancel the run: the run sees its stop and
	// leaves the row alone, so the recorded reason is always "stopped by
	// user". The row is updated whether or not a run is found here, since
	// the job may have been started by a previous process.
	err = h.runs.Stop(jobID, func() error {
		return h.database.StopDiscoveryJob(r.Context(), jobID, discoveryStoppedByUser)
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			h.writeStopNotRunning(w, r, jobID)
			return
		}
		handleDatabaseError(w, r, err, "stop", "discovery job", h.logger)
		return
	}

	response := JobStoppedResponse{
		ID:        jobID,
		Status:    statusStopped,
		Message:   "discovery job has been stopped",
		Timestamp: time.Now().UTC(),
		RequestID: requestID,
	}

	writeJSON(w, r, http.StatusOK, response)

	if h.metrics != nil {
		h.metrics.Counter("api_discovery_jobs_stopped_total", nil)
	}

	h.logger.Info("Discovery job stopped", "request_id", requestID, "job_id", jobID)
}

// writeStopNotRunning answers a stop that ended no running row: 409 when the
// job exists in another state, 404 when there is no such job.
func (h *DiscoveryHandler) writeStopNotRunning(w http.ResponseWriter, r *http.Request, jobID uuid.UUID) {
	job, err := h.database.GetDiscoveryJob(r.Context(), jobID)
	if err != nil {
		handleDatabaseError(w, r, err, "stop", "discovery job", h.logger)
		return
	}
	switch job.Status {
	case db.DiscoveryJobStatusCompleted:
		writeError(w, r, http.StatusConflict, fmt.Errorf("discovery job has already completed"))
	case db.DiscoveryJobStatusRunning:
		// A pending job started between the stop and this lookup.
		writeError(w, r, http.StatusConflict, fmt.Errorf("discovery job started while it was being stopped; try again"))
	default:
		writeError(w, r, http.StatusConflict, fmt.Errorf("discovery job is not running (status %s)", job.Status))
	}
}

// Helper methods

// validateDiscoveryRequest validates a discovery request.
func (h *DiscoveryHandler) validateDiscoveryRequest(req *DiscoveryRequest) error {
	if err := h.validateBasicFields(req); err != nil {
		return err
	}
	method, err := canonicalDiscoveryMethod("method", req.Method)
	if err != nil {
		return err
	}
	req.Method = method
	if err := h.validateNetworks(req.Networks); err != nil {
		return err
	}
	return nil
}

func (h *DiscoveryHandler) validateBasicFields(req *DiscoveryRequest) error {
	if utf8.RuneCountInString(req.Name) > maxDiscoveryNameLength {
		return fmt.Errorf("discovery job name too long (max %d characters)", maxDiscoveryNameLength)
	}
	if len(req.Networks) == 0 {
		return fmt.Errorf("at least one network is required")
	}
	if len(req.Networks) > 1 {
		return fmt.Errorf("only one network per discovery job is supported, got %d", len(req.Networks))
	}
	return nil
}

func (h *DiscoveryHandler) validateNetworks(networks []string) error {
	for i, network := range networks {
		if network == "" {
			return fmt.Errorf("network %d is empty", i+1)
		}
		// Try to parse as CIDR first
		if _, ipnet, err := net.ParseCIDR(network); err == nil {
			if err := discovery.ValidateNetworkSize(*ipnet); err != nil {
				return fmt.Errorf("network %d: %w", i+1, err)
			}
		} else if net.ParseIP(network) == nil {
			// Not a single IP either.
			return fmt.Errorf("network %d has invalid format: %s", i+1, network)
		}
		if utf8.RuneCountInString(network) > maxDescriptionLength {
			return fmt.Errorf("network %d too long (max %d characters)", i+1, maxDescriptionLength)
		}
	}
	return nil
}

// getDiscoveryFilters extracts filter parameters from request.
func (h *DiscoveryHandler) getDiscoveryFilters(r *http.Request) db.DiscoveryFilters {
	filters := db.DiscoveryFilters{}

	if status := r.URL.Query().Get("status"); status != "" {
		filters.Status = status
	}

	if method := r.URL.Query().Get("method"); method != "" {
		// Match jobs stored under the canonical name when a client filters
		// by an alias such as tcp_connect.
		filters.Method = method
		if canonical, ok := db.NormalizeDiscoveryMethod(method); ok {
			filters.Method = canonical
		}
	}

	filters.Unresolved, _ = strconv.ParseBool(r.URL.Query().Get("unresolved"))

	return filters
}

// requestToCreateDiscovery converts a DiscoveryRequest to a typed CreateDiscoveryJobInput for the DB layer.
func (h *DiscoveryHandler) requestToCreateDiscovery(req *DiscoveryRequest) db.CreateDiscoveryJobInput {
	// The network column rejects a CIDR with host bits (192.168.1.37/24), so
	// store the network address. Validation has already parsed each entry.
	networks := make([]string, len(req.Networks))
	for i, network := range req.Networks {
		networks[i] = network
		if _, ipnet, err := net.ParseCIDR(network); err == nil {
			networks[i] = ipnet.String()
		}
	}
	return db.CreateDiscoveryJobInput{
		Networks:  networks,
		Method:    req.Method,
		NetworkID: req.NetworkID,
	}
}

// discoveryToResponse converts a database discovery job to response format.
func (h *DiscoveryHandler) discoveryToResponse(job *db.DiscoveryJob) DiscoveryResponse {
	resp := DiscoveryResponse{
		ID:           job.ID,
		Networks:     []string{job.Network.String()},
		NetworkID:    job.NetworkID,
		Method:       job.Method,
		Enabled:      job.Status != db.DiscoveryJobStatusFailed,
		Status:       job.Status,
		HostsFound:   job.HostsDiscovered,
		CreatedAt:    job.CreatedAt,
		UpdatedAt:    job.UpdatedAt,
		LastError:    stringValue(job.ErrorMessage),
		Unprivileged: job.Unprivileged,
		Remote:       job.Remote,
	}

	// Compute progress from status
	switch job.Status {
	case db.DiscoveryJobStatusCompleted:
		resp.Progress = 100.0
	case db.DiscoveryJobStatusRunning:
		resp.Progress = estimateDiscoveryProgress(job)
	default:
		resp.Progress = 0.0
	}

	resp.StartedAt = job.StartedAt
	resp.CompletedAt = job.CompletedAt

	return resp
}

// stringValue returns *s, or "" when s is nil.
func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// estimateDiscoveryProgress returns a 0–99 progress percentage for a running
// job based on elapsed time vs the expected duration.
//
// Since nmap runs as a single blocking call with no intermediate progress
// events, and we have no progress column in the DB, we derive a synthetic
// estimate:
//
//  1. Count the usable host addresses in the stored CIDR (same logic the
//     engine uses to build its target list).
//  2. Apply the engine's timeout formula to get an expected duration.
//  3. Divide elapsed time by that expected duration, capped at 99 % so the
//     bar never reaches 100 % before the status flips to "completed".
func estimateDiscoveryProgress(job *db.DiscoveryJob) float64 {
	if job.StartedAt == nil {
		return 0.0
	}

	elapsed := time.Since(*job.StartedAt)
	if elapsed <= 0 {
		return 0.0
	}

	expected := estimateExpectedDuration(job.Network.IPNet)

	pct := (elapsed.Seconds() / expected.Seconds()) * progressPercentScale
	if pct > progressRunningCap {
		pct = progressRunningCap
	}
	// Round to one decimal place so the frontend gets a smooth-ish stream of
	// distinct values on every poll rather than long runs of the same integer.
	return math.Round(pct*10) / 10
}

// estimateExpectedDuration mirrors the engine's calculateDynamicTimeout logic
// to produce the expected wall-clock duration for a given network.
func estimateExpectedDuration(ipnet net.IPNet) time.Duration {
	targetCount := countUsableHosts(ipnet)

	multiplier := progressTimeoutMultiplierBase +
		(float64(targetCount)/progressTimeoutDivisor)*progressTimeoutMultiplierStep
	if multiplier > progressTimeoutMultiplierMax {
		multiplier = progressTimeoutMultiplierMax
	}

	d := time.Duration(float64(progressBaseTimeout) * multiplier)
	if d < progressMinTimeout {
		d = progressMinTimeout
	}
	if d > progressMaxTimeout {
		d = progressMaxTimeout
	}
	return d
}

// countUsableHosts returns the number of target IP addresses the engine would
// generate for the given network, using the same rules as generateTargetsFromCIDR.
func countUsableHosts(ipnet net.IPNet) int {
	ones, bits := ipnet.Mask.Size()
	if bits == 0 {
		return 1
	}

	// /32 — single host
	if ones == 32 {
		return 1
	}

	// /31 — RFC 3021 point-to-point, both addresses usable
	if ones == 31 && bits == 32 {
		return 2
	}

	hostBits := bits - ones
	if hostBits > maxHostBits {
		// Clamp to the engine's maxHosts default to avoid huge numbers.
		return maxUsableHosts
	}

	total := 1 << hostBits
	// Subtract network and broadcast for standard subnets.
	if ones < minPointToPoint {
		total -= 2
	}
	if total < 0 {
		total = 0
	}
	// Respect the engine's default maxHosts cap.
	if total > maxUsableHosts {
		total = maxUsableHosts
	}
	return total
}
