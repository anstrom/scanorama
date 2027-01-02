// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements scan management endpoints including CRUD operations,
// scan execution control, and result retrieval.
//
// Validation and lifecycle business rules live in services.ScanService; this
// handler is a thin HTTP adapter (parse → call service → write response).
package handlers

import (
	"context"
	"fmt"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	labelScanType       = "scan_type"
	scanStatusCompleted = "completed"
	scanStatusFailed    = "failed"
	scanStatusRunning   = "running"
	entityTypeScan      = "scan"
	entityTypeScans     = "scans"
)

// ScanHandler handles scan-related API endpoints.
type ScanHandler struct {
	service    ScanServicer
	names      *services.HostNamer
	logger     *slog.Logger
	metrics    *metrics.Registry
	dispatcher ScanEnqueuer
	importer   ScanImporter
}

// NewScanHandler creates a new scan handler.
func NewScanHandler(service ScanServicer, logger *slog.Logger, metricsManager *metrics.Registry) *ScanHandler {
	return &ScanHandler{
		service: service,
		logger:  logger.With("handler", "scan"),
		metrics: metricsManager,
	}
}

// SetScanDispatcher configures the dispatcher that queues API-started scans.
// A started scan stays pending until a worker is free. Without a dispatcher
// (a server with no database) scans cannot be started.
func (h *ScanHandler) SetScanDispatcher(d ScanEnqueuer) {
	h.dispatcher = d
}

// ScanRequest represents a scan creation request.
//
// With ProfileID set, ScanType, Ports and OSDetection are optional overrides;
// omitted ones take the profile's values (see services.ScanService.CreateScan).
type ScanRequest struct {
	// TargetHostIDs maps selected target IPs to host IDs on creation. The worker
	// skips an IP if that host no longer holds it when the scan starts.
	TargetHostIDs map[string]uuid.UUID `json:"target_host_ids,omitempty"`
	// ExcludeSlow omits known slow targets for this scan only, on creation.
	ExcludeSlow bool `json:"exclude_slow,omitempty"`
	// Name and Targets are required on create.
	Name        string   `json:"name" validate:"required,min=1,max=255"`
	Description string   `json:"description,omitempty"`
	Targets     []string `json:"targets" validate:"required,min=1"`
	ScanType    string   `json:"scan_type,omitempty" validate:"omitempty,oneof=connect syn ack udp aggressive comprehensive"` //nolint:lll
	OSDetection *bool    `json:"os_detection,omitempty"`
	Ports       string   `json:"ports,omitempty"`
	ProfileID   *string  `json:"profile_id,omitempty"`
}

// ScanUpdateRequest accepts editable fields and the configuration values
// checked for conflicts on started scans.
type ScanUpdateRequest struct {
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	ScanType    string  `json:"scan_type,omitempty" enums:"connect,syn,ack,udp,aggressive,comprehensive"`
	Ports       string  `json:"ports,omitempty"`
	ProfileID   *string `json:"profile_id,omitempty"`
	// Only checked for conflicts, never stored by an update.
	Targets     []string          `json:"targets,omitempty"`
	Options     map[string]string `json:"options,omitempty"`
	OSDetection *bool             `json:"os_detection,omitempty"`
}

// ScanResponse represents a scan response.
type ScanResponse struct {
	ID          uuid.UUID         `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Targets     []string          `json:"targets"`
	ScanType    string            `json:"scan_type" enums:"connect,syn,ack,udp,aggressive,comprehensive"`
	Ports       string            `json:"ports,omitempty"`
	ProfileID   *string           `json:"profile_id,omitempty"`
	Options     map[string]string `json:"options,omitempty"`
	ScheduleID  *uuid.UUID        `json:"schedule_id,omitempty"`
	Status      string            `json:"status" enums:"pending,running,completed,failed"`
	// Stopped is true when the scan was stopped on request. Its status is
	// failed, but it did not fail on its own.
	Stopped      bool       `json:"stopped"`
	Progress     float64    `json:"progress"`
	StartTime    *time.Time `json:"started_at,omitempty"`
	EndTime      *time.Time `json:"completed_at,omitempty"`
	DurationMs   *int64     `json:"duration_ms,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	ErrorMessage *string    `json:"error_message,omitempty"`
	PortsScanned *string    `json:"ports_scanned,omitempty"`
	// Measurements for the selected host in host scan history.
	HostDurationMs *int `json:"host_duration_ms,omitempty"`
	HostPortCount  *int `json:"host_port_count,omitempty"`
	// Source is what started the scan; NetworkID is set for a scan started for
	// a network. HostsUp and OpenPorts summarize the result.
	Source    *string    `json:"source,omitempty" enums:"api,auto,scheduled,remote"`
	NetworkID *uuid.UUID `json:"network_id,omitempty"`
	HostsUp   *int       `json:"hosts_up,omitempty"`
	OpenPorts *int       `json:"open_ports,omitempty"`
	// NmapVersion is the nmap that ran the scan, which names the service and
	// OS fingerprint databases its results come from. Omitted for a scan that
	// did not record it.
	NmapVersion *string `json:"nmap_version,omitempty" example:"7.94SVN"`
	// SkippedTargets lists selected hosts that no longer held their addresses
	// and targets nmap rejected during a scan of the remaining targets.
	// The list is limited to 100. SkippedTargetCount counts every one.
	SkippedTargets     []db.SkippedTarget `json:"skipped_targets"`
	SkippedTargetCount int                `json:"skipped_target_count"`
	*ScanRowDetails
}

// ScanResultsResponse represents one page of a scan's results.
// TotalPorts counts every result of the scan. Pagination uses the count of
// results matching the requested state, when one is supplied.
type ScanResultsResponse struct {
	ScanID      uuid.UUID       `json:"scan_id"`
	TotalHosts  int             `json:"total_hosts"`
	TotalPorts  int             `json:"total_ports"`
	OpenPorts   int             `json:"open_ports"`
	ClosedPorts int             `json:"closed_ports"`
	Results     []ScanResult    `json:"results"`
	Summary     *db.ScanSummary `json:"summary"`
	Pagination  PaginationInfo  `json:"pagination"`
	GeneratedAt time.Time       `json:"generated_at"`
}

// ScanResult represents an individual scan result.
type ScanResult struct {
	// Per-host time repeated across port rows.
	ScanDurationMs *int      `json:"scan_duration_ms,omitempty"`
	ID             uuid.UUID `json:"id"`
	HostIP         string    `json:"host_ip"`
	db.HostName
	// Hostname repeats DisplayName and is left out for a host without a name.
	Hostname     string    `json:"hostname,omitempty"`
	Port         int       `json:"port"`
	Protocol     string    `json:"protocol"`
	State        string    `json:"state"`
	Service      string    `json:"service,omitempty"`
	ScanTime     time.Time `json:"scan_time"`
	OSName       string    `json:"os_name,omitempty"`
	OSFamily     string    `json:"os_family,omitempty"`
	OSVersion    string    `json:"os_version,omitempty"`
	OSConfidence *int      `json:"os_confidence,omitempty"`
}

// ListScans handles GET /api/v1/scans - list scans with filtering and pagination.
//
//	@Summary	List scans
//	@Description	Get paginated list of scans with optional filtering.
//	@Description	With combine_smart_scans=true, all steps of one Smart Scan of a host are one item: filters, counts
//	@Description	and pages apply to the combined items, and host, network_name, profile_name, started_by and
//	@Description	smart_scan are set where known. A combined item has the Smart Scan's id, which names no scan.
//	@Tags	Scans
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	status query string false "Filter by status" Enums(pending,running,completed,failed)
//	@Param	scan_type query string false "Filter by scan type" Enums(connect,syn,ack,udp,aggressive,comprehensive)
//	@Param	profile_id query string false "Filter by profile ID"
//	@Param	source query string false "Only scans started by this source; remote is a scan another machine ran and sent here" Enums(api,auto,scheduled,remote)
//	@Param	hide_automatic query bool false "Leave out scans queued by the smart-scan follow-up (auto) or by a schedule; a smart scan started through the API still lists" default(false)
//	@Param	unresolved query bool false "Only scans that failed in the last 24 hours, without those a user stopped and those that a later completed scan of the same targets made up for" default(false)
//	@Param	stopped query bool false "true: only scans that were stopped on request; false: leave them out. Their status is failed"
//	@Param	search query string false "Match a scan's name or targets, case-insensitively; with combine_smart_scans also the device's name"
//	@Param	combine_smart_scans query bool false "List all steps of one Smart Scan as one item" default(false)
//	@Param	kind query string false "Only Smart Scans, other scans of one device, or scans of a network, a range or several targets. Needs combine_smart_scans" Enums(smart,device,network)
//	@Param	sort_by query string false "Sort column; without it, scans sort by created_at descending" Enums(status,created_at,started_at,completed_at,duration,scan_type)
//	@Param	sort_order query string false "Sort direction, applied with sort_by" Enums(asc,desc) default(asc)
//	@Success	200 {object} PaginatedResponse{data=[]ScanResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans [get]
//	@ID	listScans
func (h *ScanHandler) ListScans(w http.ResponseWriter, r *http.Request) {
	if err := validateScanListParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if combinesSmartScans(r) {
		h.listScanRows(w, r)
		return
	}
	listOp := &ListOperation[*db.Scan, db.ScanFilters]{
		EntityType: entityTypeScans,
		MetricName: "api_scans_listed_total",
		Logger:     h.logger,
		Metrics:    h.metrics,
		GetFilters: h.getScanFilters,
		ListFromDB: h.service.ListScans,
		ToResponse: func(scan *db.Scan) interface{} {
			return h.scanToResponse(scan)
		},
	}
	listOp.Execute(w, r)
}

// CreateScan handles POST /api/v1/scans — create a new scan.
// Input validation (name, targets, scan type, ports, profile existence) is
// performed by the service; validation errors are returned as HTTP 400.
//
//	@Summary	Create scan
//	@Description	Create a new network scan job. With profile_id, scan_type, ports and os_detection
//	@Description	are optional overrides of the profile's values; without it, scan_type and ports are required.
//	@Description	Returns 400 when enabled network exclusions cover every target.
//	@Description	Returns 400 when a CIDR or octet range target covers more than 65,536 addresses
//	@Description	(an IPv4 /16 or IPv6 /112), or when all targets together do.
//	@Description	Mixed IPv4 and IPv6 targets run as one scan with a separate nmap process per family.
//	@Tags	Scans
//	@Accept	json
//	@Produce	json
//	@Param	scan body ScanRequest true "Scan configuration"
//	@Success	201 {object} ScanResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse "Profile not found"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans [post]
//	@ID	createScan
func (h *ScanHandler) CreateScan(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Creating scan", "request_id", requestID)

	var req ScanRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if err := h.validateScanRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	scan, err := h.service.CreateScan(r.Context(), h.requestToCreateScan(&req))
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to create scan")
		return
	}

	response := h.scanToResponse(scan)

	h.logger.Info("Scan created successfully",
		"request_id", requestID,
		"scan_id", response.ID,
		"scan_name", response.Name)

	writeJSON(w, r, http.StatusCreated, response)

	if h.metrics != nil {
		h.metrics.Counter("api_scans_created_total", map[string]string{
			labelScanType: scan.ScanType,
		})
	}
}

// GetScan handles GET /api/v1/scans/{id} — get a specific scan.
//
//	@Summary	Get scan
//	@Description	Get scan details by ID
//	@Tags	Scans
//	@Produce	json
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Success	200 {object} ScanResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId} [get]
//	@ID	getScan
func (h *ScanHandler) GetScan(w http.ResponseWriter, r *http.Request) {
	scanID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.Scan]{
		EntityType: entityTypeScan,
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteGet(w, r, scanID, h.service.GetScan,
		func(scan *db.Scan) interface{} {
			return h.scanToResponse(scan)
		}, "api_scans_retrieved_total")
}

// UpdateScan handles PUT /api/v1/scans/{id} — update a scan.
//
//	@Summary	Update scan
//	@Description	Update an existing scan configuration.
//	@Description	name, scan_type and ports are validated as on create
//	@Description	when set; an invalid value returns 400. name and description can be changed at any time.
//	@Description	Once a scan has started (waiting for a worker, running or finished), a request that would
//	@Description	change its targets, ports, scan_type, profile_id, options or os_detection returns 409 and
//	@Description	changes nothing. Sending the value the scan already has, or an empty one, is not a change.
//	@Description	targets are compared in order. targets, options and os_detection are not stored by an update.
//	@Tags	Scans
//	@Accept	json
//	@Produce	json
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Param	scan body ScanUpdateRequest true "Updated scan configuration"
//	@Success	200 {object} ScanResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId} [put]
//	@ID	updateScan
func (h *ScanHandler) UpdateScan(w http.ResponseWriter, r *http.Request) {
	UpdateEntity[db.Scan, db.UpdateScanInput](
		w, r,
		"scan",
		h.logger,
		h.metrics,
		func(r *http.Request) (db.UpdateScanInput, error) {
			var req ScanUpdateRequest
			if err := parseJSON(r, &req); err != nil {
				return db.UpdateScanInput{}, err
			}
			if err := validateScanUpdateRequest(&req); err != nil {
				return db.UpdateScanInput{}, err
			}
			return h.requestToUpdateScan(&req), nil
		},
		h.service.UpdateScan,
		func(scan *db.Scan) interface{} {
			return h.scanToResponse(scan)
		},
		"api_scans_updated_total")
}

// DeleteScan handles DELETE /api/v1/scans/{id} — delete a scan.
//
//	@Summary	Delete scan
//	@Description	Cancel running scan or delete completed scan
//	@Tags	Scans
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId} [delete]
//	@ID	deleteScan
func (h *ScanHandler) DeleteScan(w http.ResponseWriter, r *http.Request) {
	scanID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.Scan]{
		EntityType: entityTypeScan,
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteDelete(w, r, scanID, h.service.DeleteScan, "api_scans_deleted_total")
}

// GetScanResults handles GET /api/v1/scans/{id}/results - get scan results.
//
//	@Summary	Get scan results
//	@Description	Get detailed results from a completed scan
//	@Tags	Scans
//	@Produce	json
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	state query string false "Filter results by port state" Enums(open, closed, filtered, unknown)
//	@Success	200 {object} ScanResultsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId}/results [get]
//	@ID	getScanResults
func (h *ScanHandler) GetScanResults(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// Extract scan ID from URL
	scanID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Getting scan results", "request_id", requestID, "scan_id", scanID)

	// Parse pagination parameters
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	state := r.URL.Query().Get("state")
	switch state {
	case "", db.PortStateOpen, db.PortStateClosed, db.PortStateFiltered, db.PortStateUnknown:
	default:
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("port state must be open, closed, filtered, or unknown"))
		return
	}

	// Verify the scan exists before querying results.
	if _, err := h.service.GetScan(r.Context(), scanID); err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("scan not found"))
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to look up scan", "scan_id", scanID)
		return
	}

	// Get scan results from database
	results, total, err := h.service.GetScanResults(r.Context(), scanID, params.Offset, params.PageSize, state)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("scan not found"))
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to retrieve scan results", "scan_id", scanID)
		return
	}

	// Get scan summary
	summary, err := h.service.GetScanSummary(r.Context(), scanID)
	if err != nil {
		h.logger.Warn("Failed to get scan summary", "request_id", requestID, "scan_id", scanID, "error", err)
		summary = &db.ScanSummary{
			ScanID:      scanID,
			TotalHosts:  0,
			TotalPorts:  0,
			OpenPorts:   0,
			ClosedPorts: 0,
			Duration:    0,
		}
	}

	// Convert to response format
	scanResults := make([]ScanResult, len(results))
	for i, result := range results {
		scanResults[i] = h.resultToResponse(result)
	}
	if err := h.nameResults(r.Context(), scanResults, results); err != nil {
		handleInternalError(w, r, h.logger, err, "failed to retrieve scan results", "scan_id", scanID)
		return
	}

	response := ScanResultsResponse{
		ScanID:      scanID,
		TotalHosts:  summary.TotalHosts,
		TotalPorts:  summary.TotalPorts,
		OpenPorts:   summary.OpenPorts,
		ClosedPorts: summary.ClosedPorts,
		Results:     scanResults,
		Summary:     summary,
		Pagination:  newPaginationInfo(params, total),
		GeneratedAt: time.Now().UTC(),
	}
	if state == "" {
		response.TotalPorts = int(total)
	}

	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_scan_results_retrieved_total", map[string]string{
			"scan_id": scanID.String(),
		})
	}
}

// StartScan handles POST /api/v1/scans/{id}/start — submit a scan for execution.
// The scan stays pending until a worker picks it up, also when the queue is
// full; the response is 202 either way. State-machine checks (already queued,
// running or finished) are enforced below the handler.
//
//	@Summary	Start scan
//	@Description	Submit a pending scan for execution. The scan stays pending until a worker picks it up, also
//	@Description	when the scan queue is full; it then runs automatically.
//	@Tags	Scans
//	@Produce	json
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Success	202 {object} ScanResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId}/start [post]
//	@ID	startScan
func (h *ScanHandler) StartScan(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	scanID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Starting scan execution", "request_id", requestID, "scan_id", scanID)

	if h.dispatcher == nil {
		writeError(w, r, http.StatusServiceUnavailable, fmt.Errorf("scan queue not available"))
		return
	}

	scan, err := h.dispatcher.Enqueue(r.Context(), scanID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("scan not found"))
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to start scan", "scan_id", scanID)
		return
	}

	writeJSON(w, r, http.StatusAccepted, h.scanToResponse(scan))

	if h.metrics != nil {
		h.metrics.Counter("api_scans_started_total", map[string]string{
			labelScanType: scan.ScanType,
		})
	}

	h.logger.Info("Scan submitted", "request_id", requestID, "scan_id", scanID, "status", scan.Status)
}

// StopScan handles POST /api/v1/scans/{id}/stop — stop scan execution.
//
//	@Summary	Stop scan
//	@Description	Stop a running scan (it is marked failed with "stopped by user"), or cancel a scan that is
//	@Description	waiting for a worker (it is marked failed with "cancelled before it started")
//	@Tags	Scans
//	@Produce	json
//	@Param	scanId path string true "Scan ID" format(uuid)
//	@Success	200 {object} JobStoppedResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/{scanId}/stop [post]
//	@ID	stopScan
func (h *ScanHandler) StopScan(w http.ResponseWriter, r *http.Request) {
	scanID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	jobOp := &JobControlOperation{
		EntityType: entityTypeScan,
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	jobOp.ExecuteStop(w, r, scanID, func(ctx context.Context, id uuid.UUID) error {
		return h.service.StopScan(ctx, id)
	}, "api_scans_stopped_total")
}

// Helper methods

// validRequestScanTypes lists the scan types a scan request may name.
var validRequestScanTypes = map[string]bool{
	scanTypeConnect: true, scanTypeSYN: true, scanTypeACK: true,
	scanTypeUDP: true, scanTypeAggressive: true, scanTypeComprehensive: true,
}

// validateScanRequest validates a scan request at the HTTP layer.
// Deep business-rule validation (scan type, port spec, target format, profile
// existence) is enforced by ScanService.CreateScan; this method is kept for
// tests that exercise individual validation paths directly.
func (h *ScanHandler) validateScanRequest(req *ScanRequest) error {
	if req.Name == "" {
		return fmt.Errorf("scan name is required")
	}

	if utf8.RuneCountInString(req.Name) > services.MaxScanNameLength {
		return fmt.Errorf("scan name too long (max %d characters)", services.MaxScanNameLength)
	}

	if len(req.Targets) == 0 {
		return fmt.Errorf("at least one target is required")
	}

	if len(req.Targets) > services.MaxTargetCount {
		return fmt.Errorf("too many targets (max %d)", services.MaxTargetCount)
	}

	hasProfile := req.ProfileID != nil && *req.ProfileID != ""
	// With a profile, an empty scan type means "use the profile's".
	useProfileType := hasProfile && req.ScanType == ""
	if !useProfileType && !validRequestScanTypes[req.ScanType] {
		return fmt.Errorf("invalid scan type: %s", req.ScanType)
	}

	if err := validateRequestTargets(req.Targets); err != nil {
		return err
	}

	if req.Ports == "" {
		// With a profile, empty ports mean "use the profile's".
		if hasProfile {
			return nil
		}
		return fmt.Errorf("ports is required")
	}
	return services.ParsePortSpec(req.Ports)
}

// validateScanUpdateRequest validates the fields of an update request that
// requestToUpdateScan applies, with the rules used on create.
func validateScanUpdateRequest(req *ScanUpdateRequest) error {
	if len(req.Targets) > 0 {
		if err := validateRequestTargets(req.Targets); err != nil {
			return err
		}
	}
	if utf8.RuneCountInString(req.Name) > services.MaxScanNameLength {
		return fmt.Errorf("scan name too long (max %d characters)", services.MaxScanNameLength)
	}
	if req.ScanType != "" && !validRequestScanTypes[req.ScanType] {
		return fmt.Errorf("invalid scan type: %s", req.ScanType)
	}
	if req.Ports != "" {
		return services.ParsePortSpec(req.Ports)
	}
	return nil
}

// validScanStatuses are the values of scan_jobs.status, the only ones
// ?status= can match.
var validScanStatuses = map[string]bool{
	db.ScanJobStatusPending:   true,
	db.ScanJobStatusRunning:   true,
	db.ScanJobStatusCompleted: true,
	db.ScanJobStatusFailed:    true,
}

// validateScanListParams rejects an unknown ?status= or ?scan_type= value,
// which would otherwise match no scan and return an empty list. Shared by
// ListScans and ExportScans, which both read the params via getScanFilters.
func validateScanListParams(r *http.Request) error {
	if status := r.URL.Query().Get(responseKeyStatus); status != "" && !validScanStatuses[status] {
		return fmt.Errorf("unknown status %q: must be one of pending, running, completed, failed", status)
	}
	if scanType := r.URL.Query().Get(labelScanType); scanType != "" && !validRequestScanTypes[scanType] {
		return fmt.Errorf(
			"unknown scan_type %q: must be one of connect, syn, ack, udp, aggressive, comprehensive", scanType)
	}
	if err := validateScanRowParams(r); err != nil {
		return err
	}
	return validateScanSourceParams(r)
}

// maxScanSearchLength bounds ?search=, which is bound as a LIKE pattern.
const maxScanSearchLength = 255

// validateBoolParam rejects a query parameter that is set but not a boolean.
func validateBoolParam(r *http.Request, name string) error {
	if v := r.URL.Query().Get(name); v != "" {
		if _, err := strconv.ParseBool(v); err != nil {
			return fmt.Errorf("invalid %s %q: must be true or false", name, v)
		}
	}
	return nil
}

// validateScanSourceParams rejects an unknown ?source=, a ?hide_automatic=
// ?unresolved= or ?stopped= that is not a boolean, and an over-long ?search=.
func validateScanSourceParams(r *http.Request) error {
	q := r.URL.Query()
	switch src := q.Get("source"); src {
	case "", db.ScanSourceAPI, db.ScanSourceAuto, db.ScanSourceScheduled, db.ScanSourceRemote:
	default:
		return fmt.Errorf("unknown source %q: must be one of api, auto, scheduled, remote", src)
	}
	for _, name := range []string{"hide_automatic", "unresolved", "stopped"} {
		if err := validateBoolParam(r, name); err != nil {
			return err
		}
	}
	if utf8.RuneCountInString(q.Get("search")) > maxScanSearchLength {
		return fmt.Errorf("search too long (max %d characters)", maxScanSearchLength)
	}
	return nil
}

// validateRequestTargets checks each target's format and length, then the
// number of addresses the targets cover.
func validateRequestTargets(targets []string) error {
	for i, target := range targets {
		if err := nmapexec.RejectZoneID(target); err != nil {
			return err
		}
		if target == "" {
			return fmt.Errorf("target %d is empty", i+1)
		}
		if utf8.RuneCountInString(target) > services.MaxTargetLength {
			return fmt.Errorf("target %d too long (max %d characters)", i+1, services.MaxTargetLength)
		}
		if !services.IsValidScanTarget(target) {
			return fmt.Errorf("target %d: %q is not a valid IP address, octet range, CIDR, or hostname", i+1, target)
		}
	}
	return services.ValidateTargetAddressCount(targets)
}

// getScanFilters extracts filter parameters from request.
func (h *ScanHandler) getScanFilters(r *http.Request) db.ScanFilters {
	filters := db.ScanFilters{}

	if status := r.URL.Query().Get("status"); status != "" {
		filters.Status = status
	}

	if scanType := r.URL.Query().Get("scan_type"); scanType != "" {
		filters.ScanType = scanType
	}

	if profileID := r.URL.Query().Get("profile_id"); profileID != "" {
		filters.ProfileID = &profileID
	}

	filters.Source = r.URL.Query().Get("source")
	filters.HideAutomatic, _ = strconv.ParseBool(r.URL.Query().Get("hide_automatic"))
	filters.Unresolved, _ = strconv.ParseBool(r.URL.Query().Get("unresolved"))
	if stopped, err := strconv.ParseBool(r.URL.Query().Get("stopped")); err == nil {
		filters.Stopped = &stopped
	}
	filters.Search = strings.TrimSpace(r.URL.Query().Get("search"))

	if sortBy := r.URL.Query().Get("sort_by"); sortBy != "" {
		filters.SortBy = sortBy
	}

	if sortOrder := r.URL.Query().Get("sort_order"); sortOrder != "" {
		filters.SortOrder = sortOrder
	}

	return filters
}

// requestToCreateScan converts a ScanRequest to a typed CreateScanInput for the DB layer.
func (h *ScanHandler) requestToCreateScan(req *ScanRequest) db.CreateScanInput {
	src := db.ScanSourceAPI
	input := db.CreateScanInput{
		Name:          req.Name,
		Description:   req.Description,
		Targets:       req.Targets,
		TargetHostIDs: req.TargetHostIDs,
		ExcludeSlow:   req.ExcludeSlow,
		ScanType:      req.ScanType,
		Ports:         req.Ports,
		ProfileID:     req.ProfileID,
		Source:        &src,
	}
	if req.OSDetection != nil {
		input.OSDetection = *req.OSDetection
		input.OSDetectionSet = true
	}
	return input
}

// requestToUpdateScan converts a ScanUpdateRequest to a typed UpdateScanInput for the DB layer.
// Only non-empty string fields are set so that absent-but-valid empty values don't
// accidentally overwrite existing data.
func (h *ScanHandler) requestToUpdateScan(req *ScanUpdateRequest) db.UpdateScanInput {
	input := db.UpdateScanInput{
		// Not stored by an update, but a change is refused once the scan has started.
		Targets:     req.Targets,
		Options:     req.Options,
		OSDetection: req.OSDetection,
	}
	if req.Name != "" {
		input.Name = &req.Name
	}
	if req.Description != "" {
		input.Description = &req.Description
	}
	if req.ScanType != "" {
		input.ScanType = &req.ScanType
	}
	if req.Ports != "" {
		input.Ports = &req.Ports
	}
	if req.ProfileID != nil && *req.ProfileID != "" {
		input.ProfileID = req.ProfileID
	}
	return input
}

// scanToResponse converts a database scan to response format.
func (h *ScanHandler) scanToResponse(scan *db.Scan) ScanResponse {
	return scanToScanResponse(scan)
}

// scanToScanResponse converts a database scan to the shape shared by every
// endpoint that lists scans, so one scan reads the same wherever it appears.
func scanToScanResponse(scan *db.Scan) ScanResponse {
	resp := ScanResponse{
		ID:          scan.ID,
		Name:        scan.Name,
		Description: scan.Description,
		Targets:     scan.Targets,
		ScanType:    scan.ScanType,
		Ports:       scan.Ports,
		ProfileID:   scan.ProfileID,
		ScheduleID:  scan.ScheduleID,
		Status:      scan.Status,
		Stopped:     scan.Stopped(),
		StartTime:   scan.StartedAt,
		EndTime:     scan.CompletedAt,
		CreatedAt:   scan.CreatedAt,
		UpdatedAt:   scan.UpdatedAt,
	}

	// Ensure Targets is never nil for JSON serialization
	if resp.Targets == nil {
		resp.Targets = []string{}
	}

	// Convert options from map[string]interface{} to map[string]string
	if scan.Options != nil {
		resp.Options = make(map[string]string, len(scan.Options))
		for k, v := range scan.Options {
			resp.Options[k] = fmt.Sprintf("%v", v)
		}
	}

	// Compute progress from status
	switch scan.Status {
	case scanStatusCompleted:
		resp.Progress = 100.0
	case scanStatusFailed:
		resp.Progress = 0.0
	case scanStatusRunning:
		resp.Progress = 50.0 // Approximation without a dedicated progress field
	default:
		resp.Progress = 0.0
	}

	resp.HostDurationMs = scan.HostDurationMs
	resp.HostPortCount = scan.HostPortCount
	resp.DurationMs = db.DurationMs(scan.StartedAt, scan.CompletedAt)

	resp.ErrorMessage = scan.ErrorMessage
	resp.PortsScanned = scan.PortsScanned
	resp.NmapVersion = scan.NmapVersion
	resp.SkippedTargets = scan.SkippedTargets
	if resp.SkippedTargets == nil {
		resp.SkippedTargets = []db.SkippedTarget{}
	}
	resp.SkippedTargetCount = scan.SkippedTargetCount
	resp.Source = scan.Source
	resp.NetworkID = scan.NetworkID
	resp.HostsUp = scan.HostsUp
	resp.OpenPorts = scan.OpenPorts

	return resp
}

// resultToResponse converts a database scan result to response format.
func (h *ScanHandler) resultToResponse(result *db.ScanResult) ScanResult {
	return ScanResult{
		ID:             result.ID,
		HostIP:         result.HostIP,
		ScanDurationMs: result.ScanDurationMs,
		Port:           result.Port,
		Protocol:       result.Protocol,
		State:          result.State,
		Service:        result.Service,
		ScanTime:       result.ScannedAt,
		OSName:         result.OSName,
		OSFamily:       result.OSFamily,
		OSVersion:      result.OSVersion,
		OSConfidence:   result.OSConfidence,
	}
}

// GetScanDiff handles GET /api/v1/scans/diff?a=<id>&b=<id>
// It compares two scans of the same host and returns a structured port diff.
//
//	@Summary	Compare two scans
//	@Description	Compare two scans of the same host and return a structured port diff.
//	@Description	New ports are marked "new", ports that disappeared are "closed",
//	@Description	ports with changed service or state are "changed", the rest are "unchanged".
//	@Tags	Scans
//	@Produce	json
//	@Param	a query string true "Scan A ID (older/baseline)" format(uuid)
//	@Param	b query string true "Scan B ID (newer/current)" format(uuid)
//	@Param	host_id query string false "Host ID, required when more than one host can be compared" format(uuid)
//	@Success	200 {object} db.ScanDiff
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/diff [get]
//	@ID	getScanDiff
func (h *ScanHandler) GetScanDiff(w http.ResponseWriter, r *http.Request) {
	aStr := r.URL.Query().Get("a")
	bStr := r.URL.Query().Get("b")

	if aStr == "" || bStr == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("query params 'a' and 'b' are required"))
		return
	}

	scanAID, err := uuid.Parse(aStr)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid scan id 'a': must be a valid UUID"))
		return
	}

	scanBID, err := uuid.Parse(bStr)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid scan id 'b': must be a valid UUID"))
		return
	}

	var hostID uuid.UUID
	if host := r.URL.Query().Get("host_id"); host != "" {
		hostID, err = uuid.Parse(host)
		if err != nil || hostID == uuid.Nil {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid host_id: must be a valid host UUID"))
			return
		}
	}
	diff, err := h.service.GetScanDiff(r.Context(), scanAID, scanBID, hostID)
	if err != nil {
		if errors.IsCode(err, errors.CodeNotFound) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to compute scan diff", "scan_a", aStr, "scan_b", bStr)
		return
	}

	writeJSON(w, r, http.StatusOK, diff)
}

// Helper functions for response utilities

// defaultScanActivityDays is the window GetScanActivity uses when ?days is absent.
const defaultScanActivityDays = 7

// GetScanActivity handles GET /api/v1/scans/activity — per-day scan counts
// by status for the last N UTC days (default 7), oldest first.
//
//	@Summary	Scan activity per day
//	@Description	Count scans per UTC day and status for the last N days, oldest first, ending today.
//	@Description	Scans are bucketed by started_at, or created_at if they never started.
//	@Description	Days without scans are included with zero counts. "running" includes pending scans.
//	@Tags	Scans
//	@Produce	json
//	@Param	days query int false "Number of days (1-90)" default(7) minimum(1) maximum(90)
//	@Success	200 {array} db.ScanActivityDay
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/scans/activity [get]
//	@ID	getScanActivity
func (h *ScanHandler) GetScanActivity(w http.ResponseWriter, r *http.Request) {
	days, err := getQueryParamInt(r, "days", defaultScanActivityDays)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid days: must be an integer"))
		return
	}

	activity, err := h.service.GetScanActivity(r.Context(), days)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to get scan activity")
		return
	}

	writeJSON(w, r, http.StatusOK, activity)
}
