// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements schedule management endpoints including CRUD operations
// and schedule activation/deactivation.
package handlers

import (
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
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

// Schedule validation constants.
const (
	maxScheduleNameLength  = 255
	maxScheduleDescLength  = 1000
	maxScheduleTagLength   = 50
	maxScheduleRetries     = 10
	scheduleStatusActive   = "active"
	scheduleStatusEnabled  = "enabled"
	scheduleStatusDisabled = "disabled"
	scheduleStatusPending  = "pending"
	scheduleTypeKey        = "scan"
	scheduleDiscoveryKey   = "discovery"
	scheduleJobConfigKeyID = "schedule_id"
	scheduleJobConfigNetID = "network_id"
	// Keys of scheduler.DiscoveryJobConfig and scheduler.ScanJobConfig.
	scheduleJobConfigMethod    = "method"
	scheduleJobConfigDetectOS  = "detect_os"
	scheduleJobConfigLiveHosts = "live_hosts_only"
	scheduleJobConfigProfileID = "profile_id"
	scheduleJobConfigOSFamily  = "os_family"
	scheduleJobConfigMaxAge    = "max_age_hours"
	scheduleJobConfigDiscover  = "discover_first"
	scheduleJobConfigRetry     = "retry_on_error"
	scheduleJobConfigNotify    = "notify_on_fail"
	scheduleJobConfigMaxRetry  = "max_retries"
	scheduleJobConfigEmails    = "notify_emails"
	scheduleJobConfigTags      = "tags"
	scheduleJobConfigOptions   = "options"
	scheduleJobConfigLimit     = "limit"
	scheduleJobConfigScore     = "score_threshold"
	scheduleJobConfigStaleness = "max_staleness_hours"
	scheduleJobConfigCIDR      = "network_cidr"
)

// ScheduleHandler handles schedule-related API endpoints.
type ScheduleHandler struct {
	service ScheduleServicer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewScheduleHandler creates a new schedule handler.
func NewScheduleHandler(
	service ScheduleServicer, logger *slog.Logger, metricsManager *metrics.Registry,
) *ScheduleHandler {
	return &ScheduleHandler{
		service: service,
		logger:  logger.With("handler", "schedule"),
		metrics: metricsManager,
	}
}

// ScheduleRequest represents a schedule creation/update request.
type ScheduleRequest struct {
	Name         string            `json:"name" validate:"required,min=1,max=255"`
	Description  string            `json:"description,omitempty"`
	CronExpr     string            `json:"cron_expr" validate:"required"`
	Type         string            `json:"type" validate:"required,oneof=scan discovery"`
	NetworkID    uuid.UUID         `json:"network_id" validate:"required"`
	Enabled      bool              `json:"enabled"`
	MaxRunTime   time.Duration     `json:"max_run_time,omitempty"`
	RetryOnError bool              `json:"retry_on_error"`
	MaxRetries   int               `json:"max_retries,omitempty"`
	RetryDelay   time.Duration     `json:"retry_delay,omitempty"`
	Options      map[string]string `json:"options,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	NotifyOnFail bool              `json:"notify_on_fail"`
	NotifyEmails []string          `json:"notify_emails,omitempty"`
	// Method and DetectOS apply to discovery schedules. An empty method uses
	// the network's own discovery method.
	Method   string `json:"method,omitempty" enums:"ping,tcp,arp,icmp,dns"`
	DetectOS bool   `json:"detect_os,omitempty"`
	// LiveHostsOnly, ProfileID, OSFamily and MaxAgeHours apply to scan
	// schedules: which of the network's hosts to scan, and with which profile.
	LiveHostsOnly bool     `json:"live_hosts_only,omitempty"`
	ProfileID     string   `json:"profile_id,omitempty"`
	OSFamily      []string `json:"os_family,omitempty"`
	MaxAgeHours   int      `json:"max_age_hours,omitempty"`
	// DiscoverFirst, for scan schedules, runs the network's discovery before
	// each scan so new hosts are scanned in the same run.
	DiscoverFirst bool `json:"discover_first,omitempty"`
}

// ScheduleResponse represents a schedule response.
type ScheduleResponse struct {
	ID           uuid.UUID         `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	CronExpr     string            `json:"cron_expr"`
	Type         string            `json:"type" enums:"scan,discovery,smart_scan"`
	NetworkID    string            `json:"network_id,omitempty"`
	NetworkName  string            `json:"network_name,omitempty"`
	Enabled      bool              `json:"enabled"`
	MaxRunTime   time.Duration     `json:"max_run_time,omitempty"`
	RetryOnError bool              `json:"retry_on_error"`
	MaxRetries   int               `json:"max_retries,omitempty"`
	RetryDelay   time.Duration     `json:"retry_delay,omitempty"`
	Options      map[string]string `json:"options,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	NotifyOnFail bool              `json:"notify_on_fail"`
	NotifyEmails []string          `json:"notify_emails,omitempty"`
	// Method and DetectOS apply to discovery schedules. An empty method uses
	// the network's own discovery method.
	Method   string `json:"method,omitempty" enums:"ping,tcp,arp,icmp,dns"`
	DetectOS bool   `json:"detect_os,omitempty"`
	// LiveHostsOnly, ProfileID, OSFamily and MaxAgeHours apply to scan
	// schedules: which of the network's hosts to scan, and with which profile.
	LiveHostsOnly bool     `json:"live_hosts_only,omitempty"`
	ProfileID     string   `json:"profile_id,omitempty"`
	OSFamily      []string `json:"os_family,omitempty"`
	MaxAgeHours   int      `json:"max_age_hours,omitempty"`
	DiscoverFirst bool     `json:"discover_first,omitempty"`
	// ScoreThreshold, MaxStalenessHours, NetworkCIDR and Limit are a smart
	// scan schedule's settings.
	ScoreThreshold    int    `json:"score_threshold,omitempty"`
	MaxStalenessHours int    `json:"max_staleness_hours,omitempty"`
	NetworkCIDR       string `json:"network_cidr,omitempty"`
	Limit             int    `json:"limit,omitempty"`
	Status            string `json:"status"`
	// Timezone is the zone the scheduler evaluates cron expressions in.
	Timezone string     `json:"timezone"`
	LastRun  *time.Time `json:"last_run,omitempty"`
	NextRun  *time.Time `json:"next_run,omitempty"`
	// RunCount counts the schedule's runs, including skipped ones (its network
	// was disabled or gone, or already being discovered).
	RunCount int `json:"run_count"`
	// SuccessCount counts runs that succeeded: a scan run whose host scans all
	// succeeded, a discovery run whose discovery completed, a smart scan run
	// whose batch was queued (the queued scans are not waited for).
	SuccessCount int `json:"success_count"`
	// ErrorCount counts runs that failed.
	ErrorCount int `json:"error_count"`
	// LastError is why the last run failed; absent when it did not.
	LastError string `json:"last_error,omitempty"`
	// LastDuration is how long the last run took, in nanoseconds: for a
	// smart scan run, until its batch was queued.
	LastDuration *time.Duration `json:"last_duration,omitempty"`
	AvgDuration  *time.Duration `json:"avg_duration,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	CreatedBy    string         `json:"created_by,omitempty"`
}

// ListSchedules handles GET /api/v1/schedules - list all schedules with pagination.
//
//	@Summary	List schedules
//	@Description	Get paginated list of scheduled scans
//	@Tags	Schedules
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	type query string false "Filter by schedule type" Enums(scan,discovery,smart_scan)
//	@Param	enabled query bool false "Filter by enabled state"
//	@Param	sort_by query string false "Sort column"
//	@Param	sort_order query string false "Sort direction" Enums(asc,desc)
//	@Success	200 {object} PaginatedResponse{data=[]ScheduleResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules [get]
//	@ID	listSchedules
func (h *ScheduleHandler) ListSchedules(w http.ResponseWriter, r *http.Request) {
	if v := r.URL.Query().Get("enabled"); v != "" {
		if _, err := strconv.ParseBool(v); err != nil {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid enabled %q: must be true or false", v))
			return
		}
	}
	switch v := r.URL.Query().Get("type"); v {
	case "", db.ScheduledJobTypeScan, db.ScheduledJobTypeDiscovery, db.ScheduledJobTypeSmartScan:
	default:
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid type %q: must be one of %s, %s, %s",
			v, db.ScheduledJobTypeScan, db.ScheduledJobTypeDiscovery, db.ScheduledJobTypeSmartScan))
		return
	}
	listOp := &ListOperation[*db.Schedule, db.ScheduleFilters]{
		EntityType: "schedules",
		MetricName: "api_schedules_listed_total",
		Logger:     h.logger,
		Metrics:    h.metrics,
		GetFilters: h.getScheduleFilters,
		ListFromDB: h.service.ListSchedules,
		ToResponse: func(schedule *db.Schedule) interface{} {
			return h.scheduleToResponse(schedule)
		},
	}
	listOp.Execute(w, r)
}

// CreateSchedule handles POST /api/v1/schedules - create a new schedule.
//
//	@Summary	Create schedule
//	@Description	Create a new scheduled scan. The network, and the profile of a scan schedule, must exist,
//	@Description	and the cron expression must fire at least once.
//	@Tags	Schedules
//	@Accept	json
//	@Produce	json
//	@Param	schedule body ScheduleRequest true "Schedule configuration"
//	@Success	201 {object} ScheduleResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules [post]
//	@ID	createSchedule
func (h *ScheduleHandler) CreateSchedule(w http.ResponseWriter, r *http.Request) {
	var req ScheduleRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.validateScheduleRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if !h.checkScheduleReferences(w, r, req.NetworkID, scanProfileID(&req)) {
		return
	}
	schedule, err := h.service.CreateSchedule(r.Context(), h.requestToCreateSchedule(&req))
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, fmt.Errorf("a schedule named %q already exists", req.Name))
			return
		}
		h.logger.Error("Failed to create schedule", "request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to create schedule: %w", err))
		return
	}
	writeJSON(w, r, http.StatusCreated, h.scheduleToResponse(schedule))
	if h.metrics != nil {
		h.metrics.Counter("api_schedules_created_total", nil)
	}
}

// GetSchedule handles GET /api/v1/schedules/{id} - get a specific schedule.
//
//	@Summary	Get schedule
//	@Description	Get schedule details by ID
//	@Tags	Schedules
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	200 {object} ScheduleResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId} [get]
//	@ID	getSchedule
func (h *ScheduleHandler) GetSchedule(w http.ResponseWriter, r *http.Request) {
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.Schedule]{
		EntityType: "schedule",
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteGet(w, r, scheduleID,
		h.service.GetSchedule,
		func(schedule *db.Schedule) interface{} {
			return h.scheduleToResponse(schedule)
		},
		"api_schedules_retrieved_total")
}

// UpdateSchedule handles PUT /api/v1/schedules/{id} - update a schedule.
//
//	@Summary	Update schedule
//	@Description	Update schedule configuration. The network, and the profile of a scan schedule, must exist,
//	@Description	and the cron expression must fire at least once.
//	@Tags	Schedules
//	@Accept	json
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Param	schedule body ScheduleRequest true "Updated schedule configuration"
//	@Success	200 {object} ScheduleResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Failure	409 {object} ErrorResponse "The name is taken, or the schedule is a smart scan"
//	@Router	/schedules/{scheduleId} [put]
//	@ID	updateSchedule
func (h *ScheduleHandler) UpdateSchedule(w http.ResponseWriter, r *http.Request) {
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req ScheduleRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.validateScheduleRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if !h.checkChangedScheduleReferences(w, r, scheduleID, &req) {
		return
	}
	schedule, err := h.service.UpdateSchedule(r.Context(), scheduleID, h.requestToUpdateSchedule(&req))
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("schedule not found"))
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, fmt.Errorf("a schedule named %q already exists", req.Name))
			return
		}
		h.logger.Error("Failed to update schedule", "request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to update schedule: %w", err))
		return
	}
	writeJSON(w, r, http.StatusOK, h.scheduleToResponse(schedule))
	if h.metrics != nil {
		h.metrics.Counter("api_schedules_updated_total", nil)
	}
}

// DeleteSchedule handles DELETE /api/v1/schedules/{id} - delete a schedule.
//
//	@Summary	Delete schedule
//	@Description	Delete scheduled scan
//	@Tags	Schedules
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId} [delete]
//	@ID	deleteSchedule
func (h *ScheduleHandler) DeleteSchedule(w http.ResponseWriter, r *http.Request) {
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.Schedule]{
		EntityType: "schedule",
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteDelete(w, r, scheduleID, h.service.DeleteSchedule, "api_schedules_deleted_total")
}

// EnableSchedule handles POST /api/v1/schedules/{id}/enable - enable a schedule.
//
//	@Summary	Enable schedule
//	@Description	Enable a scheduled scan
//	@Tags	Schedules
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	200 {object} ScheduleStateResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId}/enable [post]
//	@ID	enableSchedule
func (h *ScheduleHandler) EnableSchedule(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// Extract schedule ID from URL
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Enabling schedule", "request_id", requestID, "schedule_id", scheduleID)

	// Enable schedule in database
	err = h.service.EnableSchedule(r.Context(), scheduleID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound,
				fmt.Errorf("schedule not found"))
			return
		}
		h.logger.Error("Failed to activate schedule", "request_id", requestID, "schedule_id", scheduleID, "error", err)
		writeError(w, r, http.StatusInternalServerError,
			fmt.Errorf("failed to activate schedule: %w", err))
		return
	}

	// Get updated schedule
	schedule, err := h.service.GetSchedule(r.Context(), scheduleID)
	if err != nil {
		h.logger.Error("Failed to get schedule after enable",
			"request_id", requestID, "schedule_id", scheduleID, "error", err)
		// Still return success since the schedule was enabled
	}

	response := ScheduleStateResponse{
		ScheduleID: scheduleID,
		Status:     scheduleStatusEnabled,
		Message:    "Schedule has been enabled",
		Timestamp:  time.Now().UTC(),
		RequestID:  requestID,
	}

	if schedule != nil {
		enabled := h.scheduleToResponse(schedule)
		response.Schedule = &enabled
	}

	h.logger.Info("Schedule enabled successfully",
		"request_id", requestID,
		"schedule_id", scheduleID)

	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_schedules_enabled_total", nil)
	}
}

// DisableSchedule handles POST /api/v1/schedules/{id}/disable - disable a schedule.
//
//	@Summary	Disable schedule
//	@Description	Disable a scheduled scan
//	@Tags	Schedules
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	200 {object} ScheduleStateResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId}/disable [post]
//	@ID	disableSchedule
func (h *ScheduleHandler) DisableSchedule(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// Extract schedule ID from URL
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Disabling schedule", "request_id", requestID, "schedule_id", scheduleID)

	// Disable schedule in database
	err = h.service.DisableSchedule(r.Context(), scheduleID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound,
				fmt.Errorf("schedule not found"))
			return
		}
		h.logger.Error("Failed to deactivate schedule",
			"request_id", requestID, "schedule_id", scheduleID, "error", err)
		writeError(w, r, http.StatusInternalServerError,
			fmt.Errorf("failed to deactivate schedule: %w", err))
		return
	}

	response := ScheduleStateResponse{
		ScheduleID: scheduleID,
		Status:     scheduleStatusDisabled,
		Message:    "Schedule has been disabled",
		Timestamp:  time.Now().UTC(),
		RequestID:  requestID,
	}

	h.logger.Info("Schedule disabled successfully",
		"request_id", requestID,
		"schedule_id", scheduleID)

	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_schedules_disabled_total", nil)
	}
}

// GetScheduleNextRun handles GET /api/v1/schedules/{id}/next-run — return the next scheduled execution time.
//
//	@Summary	Get when a schedule runs next
//	@Description	next_run is null when the schedule is disabled or its cron expression never fires.
//	@Tags	Schedules
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	200 {object} ScheduleNextRunResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId}/next-run [get]
//	@ID	getScheduleNextRun
func (h *ScheduleHandler) GetScheduleNextRun(w http.ResponseWriter, r *http.Request) {
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Computing next run time", "request_id", requestID, "schedule_id", scheduleID)

	nextRun, err := h.service.NextRun(r.Context(), scheduleID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("schedule not found"))
			return
		}
		h.logger.Error("Failed to compute next run", "request_id", requestID, "schedule_id", scheduleID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to compute next run: %w", err))
		return
	}

	writeJSON(w, r, http.StatusOK, ScheduleNextRunResponse{ScheduleID: scheduleID, NextRun: nextRun})
}

// SmartScanScheduleRequest is the request body for POST /schedules/smart-scan.
type SmartScanScheduleRequest struct {
	Name              string `json:"name"`
	CronExpr          string `json:"cron_expr"`
	Enabled           bool   `json:"enabled"`
	ScoreThreshold    int    `json:"score_threshold,omitempty"`
	MaxStalenessHours int    `json:"max_staleness_hours,omitempty"`
	NetworkCIDR       string `json:"network_cidr,omitempty"`
	Limit             int    `json:"limit,omitempty" minimum:"0" maximum:"500"`
}

// CreateSmartScanSchedule handles POST /api/v1/schedules/smart-scan — creates a
// recurring smart-scan job that re-queues hosts with knowledge gaps on a cron
// schedule.
//
//	@Summary		Create a scheduled Smart Scan
//	@Description	Creates a recurring cron job that calls QueueBatch on each fire.
//	@Tags			Schedules
//	@Accept			json
//	@Produce		json
//	@Param			body	body		SmartScanScheduleRequest	true	"Smart scan schedule config"
//	@Success		201		{object}	ScheduleResponse
//	@Failure		400		{object}	ErrorResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/schedules/smart-scan [post]
//	@ID				createSmartScanSchedule
func (h *ScheduleHandler) CreateSmartScanSchedule(w http.ResponseWriter, r *http.Request) {
	var req SmartScanScheduleRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.validateSmartScanScheduleRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	input := db.CreateScheduleInput{
		Name:           req.Name,
		JobType:        db.ScheduledJobTypeSmartScan,
		CronExpression: req.CronExpr,
		Enabled:        req.Enabled,
		JobConfig:      smartScanJobConfig(&req),
	}
	schedule, err := h.service.CreateSchedule(r.Context(), input)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, fmt.Errorf("a schedule named %q already exists", req.Name))
			return
		}
		h.logger.Error("Failed to create smart scan schedule",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError,
			fmt.Errorf("failed to create smart scan schedule: %w", err))
		return
	}
	writeJSON(w, r, http.StatusCreated, h.scheduleToResponse(schedule))
	if h.metrics != nil {
		h.metrics.Counter("api_smart_scan_schedules_created_total", nil)
	}
}

// smartScanJobConfig is the job config the scheduler reads as
// scheduler.SmartScanJobConfig.
func smartScanJobConfig(req *SmartScanScheduleRequest) map[string]interface{} {
	return map[string]interface{}{
		scheduleJobConfigScore:     req.ScoreThreshold,
		scheduleJobConfigStaleness: req.MaxStalenessHours,
		scheduleJobConfigCIDR:      req.NetworkCIDR,
		scheduleJobConfigLimit:     req.Limit,
	}
}

// UpdateSmartScanSchedule handles PUT /api/v1/schedules/{id}/smart-scan —
// updates a smart scan schedule's name, cron expression, enabled state and
// settings.
//
//	@Summary		Update a scheduled Smart Scan
//	@Description	Replaces a smart scan schedule's name, cron expression, enabled state and settings.
//	@Description	A schedule of another type is a conflict.
//	@Tags			Schedules
//	@Accept			json
//	@Produce		json
//	@Param			scheduleId	path		string						true	"Schedule ID"	format(uuid)
//	@Param			body		body		SmartScanScheduleRequest	true	"Smart scan schedule config"
//	@Success		200			{object}	ScheduleResponse
//	@Failure		400			{object}	ErrorResponse
//	@Failure		404			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse	"Not a smart scan schedule, or the name is taken"
//	@Failure		500			{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/schedules/{scheduleId}/smart-scan [put]
//	@ID				updateSmartScanSchedule
func (h *ScheduleHandler) UpdateSmartScanSchedule(w http.ResponseWriter, r *http.Request) {
	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req SmartScanScheduleRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.validateSmartScanScheduleRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	existing, err := h.service.GetSchedule(r.Context(), scheduleID)
	if err != nil {
		h.writeSmartScanUpdateError(w, r, &req, err)
		return
	}
	if existing.JobType != db.ScheduledJobTypeSmartScan {
		writeError(w, r, http.StatusConflict, fmt.Errorf("schedule is not a smart scan schedule"))
		return
	}
	schedule, err := h.service.UpdateSchedule(r.Context(), scheduleID, db.UpdateScheduleInput{
		Name:           &req.Name,
		CronExpression: &req.CronExpr,
		Enabled:        &req.Enabled,
		JobConfig:      smartScanJobConfig(&req),
	})
	if err != nil {
		h.writeSmartScanUpdateError(w, r, &req, err)
		return
	}
	writeJSON(w, r, http.StatusOK, h.scheduleToResponse(schedule))
	if h.metrics != nil {
		h.metrics.Counter("api_schedules_updated_total", nil)
	}
}

// writeSmartScanUpdateError answers a failed smart scan schedule update.
func (h *ScheduleHandler) writeSmartScanUpdateError(
	w http.ResponseWriter, r *http.Request, req *SmartScanScheduleRequest, err error,
) {
	switch {
	case errors.IsCode(err, errors.CodeValidation):
		writeError(w, r, http.StatusBadRequest, err)
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, fmt.Errorf("schedule not found"))
	case errors.IsConflict(err):
		writeError(w, r, http.StatusConflict, fmt.Errorf("a schedule named %q already exists", req.Name))
	default:
		h.logger.Error("Failed to update smart scan schedule",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to update smart scan schedule: %w", err))
	}
}

// validateSmartScanScheduleRequest validates a smart scan schedule request.
func (h *ScheduleHandler) validateSmartScanScheduleRequest(req *SmartScanScheduleRequest) error {
	if req.Name == "" {
		return fmt.Errorf("schedule name is required")
	}
	if utf8.RuneCountInString(req.Name) > maxScheduleNameLength {
		return fmt.Errorf("schedule name too long (max %d characters)", maxScheduleNameLength)
	}
	if err := services.ValidateCronExpression(req.CronExpr); err != nil {
		return err
	}
	if req.ScoreThreshold < 0 || req.ScoreThreshold > 100 {
		return fmt.Errorf("score_threshold must be between 0 and 100")
	}
	if req.MaxStalenessHours < 0 {
		return fmt.Errorf("max_staleness_hours cannot be negative")
	}
	if req.Limit < 0 {
		return fmt.Errorf("limit cannot be negative")
	}
	if req.Limit > services.MaxBatchLimit {
		return fmt.Errorf("limit too high (max %d)", services.MaxBatchLimit)
	}
	if req.NetworkCIDR != "" {
		if _, _, err := net.ParseCIDR(req.NetworkCIDR); err != nil {
			return fmt.Errorf("network_cidr is not a valid CIDR: %w", err)
		}
	}
	return nil
}

// Helper methods

// scanProfileID returns the profile a request names. Only scan schedules
// store one.
func scanProfileID(req *ScheduleRequest) string {
	if req.Type == scheduleTypeKey {
		return req.ProfileID
	}
	return ""
}

// checkScheduleReferences rejects a request whose network or profile does not
// exist. uuid.Nil or an empty profileID skips that check. It writes the error
// response and returns false when the request cannot go on.
func (h *ScheduleHandler) checkScheduleReferences(
	w http.ResponseWriter, r *http.Request, networkID uuid.UUID, profileID string,
) bool {
	err := h.service.ValidateReferences(r.Context(), networkID, profileID)
	if err == nil {
		return true
	}
	if errors.IsCode(err, errors.CodeValidation) {
		writeError(w, r, http.StatusBadRequest, err)
		return false
	}
	h.logger.Error("Failed to check schedule references",
		"request_id", getRequestIDFromContext(r.Context()), "error", err)
	writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to check schedule references: %w", err))
	return false
}

// checkChangedScheduleReferences checks the network and profile of an update
// only where they differ from the stored schedule. An edit that leaves them
// as they are must not fail because one was deleted since: the edit form
// sends both back unchanged.
func (h *ScheduleHandler) checkChangedScheduleReferences(
	w http.ResponseWriter, r *http.Request, id uuid.UUID, req *ScheduleRequest,
) bool {
	existing, err := h.service.GetSchedule(r.Context(), id)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("schedule not found"))
			return false
		}
		h.logger.Error("Failed to load schedule for update",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to update schedule: %w", err))
		return false
	}
	if existing.JobType == db.ScheduledJobTypeSmartScan {
		writeError(w, r, http.StatusConflict,
			fmt.Errorf("a smart scan schedule is updated with PUT /schedules/{id}/smart-scan"))
		return false
	}
	var stored ScheduleResponse
	applyJobConfigToScheduleResponse(existing.JobConfig, &stored)

	networkID := req.NetworkID
	if stored.NetworkID == networkID.String() {
		networkID = uuid.Nil
	}
	profileID := scanProfileID(req)
	if profileID == stored.ProfileID {
		profileID = ""
	}
	return h.checkScheduleReferences(w, r, networkID, profileID)
}

// validateScheduleRequest validates a schedule request.
func (h *ScheduleHandler) validateScheduleRequest(req *ScheduleRequest) error {
	if err := h.validateBasicScheduleFields(req); err != nil {
		return err
	}
	if err := services.ValidateCronExpression(req.CronExpr); err != nil {
		return err
	}
	if err := h.validateScheduleType(req.Type); err != nil {
		return err
	}
	if err := h.validateScheduleOptions(req); err != nil {
		return err
	}
	if err := validateScheduleTargeting(req); err != nil {
		return err
	}
	return h.validateScheduleTags(req.Tags)
}

func (h *ScheduleHandler) validateBasicScheduleFields(req *ScheduleRequest) error {
	if req.Name == "" {
		return fmt.Errorf("schedule name is required")
	}
	if utf8.RuneCountInString(req.Name) > maxScheduleNameLength {
		return fmt.Errorf("schedule name too long (max %d characters)", maxScheduleNameLength)
	}
	if utf8.RuneCountInString(req.Description) > maxScheduleDescLength {
		return fmt.Errorf("description too long (max %d characters)", maxScheduleDescLength)
	}
	return nil
}

func (h *ScheduleHandler) validateScheduleType(scheduleType string) error {
	validTypes := map[string]bool{
		scheduleTypeKey:      true,
		scheduleDiscoveryKey: true,
	}
	if !validTypes[scheduleType] {
		return fmt.Errorf("invalid schedule type: %s", scheduleType)
	}
	return nil
}

// validateScheduleTargeting checks the settings that say what a discovery or
// scan job runs against.
func validateScheduleTargeting(req *ScheduleRequest) error {
	if req.Method != "" {
		method, err := canonicalDiscoveryMethod("method", req.Method)
		if err != nil {
			return err
		}
		req.Method = method
	}
	if req.MaxAgeHours < 0 {
		return fmt.Errorf("max_age_hours cannot be negative")
	}
	if req.DiscoverFirst && req.Type != scheduleTypeKey {
		return fmt.Errorf("discover_first applies only to scan schedules")
	}
	return nil
}

func (h *ScheduleHandler) validateScheduleOptions(req *ScheduleRequest) error {
	if req.NetworkID == uuid.Nil {
		return fmt.Errorf("network_id is required")
	}

	// Validate timeouts
	if req.MaxRunTime < 0 {
		return fmt.Errorf("max run time cannot be negative")
	}
	if req.MaxRunTime > 24*time.Hour {
		return fmt.Errorf("max run time too long (max 24 hours)")
	}

	// Validate retries
	if req.MaxRetries < 0 {
		return fmt.Errorf("max retries cannot be negative")
	}
	if req.MaxRetries > maxScheduleRetries {
		return fmt.Errorf("max retries too high (max %d)", maxScheduleRetries)
	}

	if req.RetryDelay < 0 {
		return fmt.Errorf("retry delay cannot be negative")
	}
	if req.RetryDelay > time.Hour {
		return fmt.Errorf("retry delay too long (max 1 hour)")
	}

	// Validate notification emails
	for i, email := range req.NotifyEmails {
		if email == "" {
			return fmt.Errorf("notification email %d is empty", i+1)
		}
		if utf8.RuneCountInString(email) > maxScheduleNameLength {
			return fmt.Errorf("notification email %d too long (max %d characters)", i+1, maxScheduleNameLength)
		}
		// Basic email format validation
		if !strings.Contains(email, "@") || !strings.Contains(email, ".") {
			return fmt.Errorf("notification email %d has invalid format: %s", i+1, email)
		}
	}
	return nil
}

func (h *ScheduleHandler) validateScheduleTags(tags []string) error {
	for i, tag := range tags {
		if tag == "" {
			return fmt.Errorf("tag %d is empty", i+1)
		}
		if utf8.RuneCountInString(tag) > maxScheduleTagLength {
			return fmt.Errorf("tag %d too long (max %d characters)", i+1, maxScheduleTagLength)
		}
	}
	return nil
}

// getScheduleFilters extracts filter parameters from request.
func (h *ScheduleHandler) getScheduleFilters(r *http.Request) db.ScheduleFilters {
	filters := db.ScheduleFilters{}

	if scheduleType := r.URL.Query().Get("type"); scheduleType != "" {
		filters.JobType = scheduleType
	}

	if enabled := r.URL.Query().Get("enabled"); enabled != "" {
		if enabledVal, err := strconv.ParseBool(enabled); err == nil {
			filters.Enabled = &enabledVal
		}
	}

	if sortBy := r.URL.Query().Get("sort_by"); sortBy != "" {
		filters.SortBy = sortBy
	}
	if sortOrder := r.URL.Query().Get("sort_order"); sortOrder != "" {
		filters.SortOrder = sortOrder
	}

	return filters
}

// buildScheduleJobConfig assembles the job_config map from a ScheduleRequest,
// packing fields that don't have dedicated DB columns.
func buildScheduleJobConfig(req *ScheduleRequest) map[string]interface{} {
	jobConfig := map[string]interface{}{
		scheduleJobConfigNetID:    req.NetworkID.String(),
		"max_run_time":            req.MaxRunTime.String(),
		scheduleJobConfigRetry:    req.RetryOnError,
		scheduleJobConfigMaxRetry: req.MaxRetries,
		"retry_delay":             req.RetryDelay.String(),
		scheduleJobConfigNotify:   req.NotifyOnFail,
		scheduleJobConfigEmails:   req.NotifyEmails,
		scheduleJobConfigTags:     req.Tags,
	}
	if req.Options != nil {
		jobConfig[scheduleJobConfigOptions] = req.Options
	}
	// The keys the scheduler reads for each job type.
	switch req.Type {
	case scheduleDiscoveryKey:
		if req.Method != "" {
			jobConfig[scheduleJobConfigMethod] = req.Method
		}
		jobConfig[scheduleJobConfigDetectOS] = req.DetectOS
	case scheduleTypeKey:
		jobConfig[scheduleJobConfigLiveHosts] = req.LiveHostsOnly
		if req.ProfileID != "" {
			jobConfig[scheduleJobConfigProfileID] = req.ProfileID
		}
		if len(req.OSFamily) > 0 {
			jobConfig[scheduleJobConfigOSFamily] = req.OSFamily
		}
		if req.MaxAgeHours > 0 {
			jobConfig[scheduleJobConfigMaxAge] = req.MaxAgeHours
		}
		if req.DiscoverFirst {
			jobConfig[scheduleJobConfigDiscover] = true
		}
	}
	return jobConfig
}

// requestToCreateSchedule converts a ScheduleRequest to a typed CreateScheduleInput for the DB layer.
func (h *ScheduleHandler) requestToCreateSchedule(req *ScheduleRequest) db.CreateScheduleInput {
	return db.CreateScheduleInput{
		Name:           req.Name,
		JobType:        req.Type,
		CronExpression: req.CronExpr,
		JobConfig:      buildScheduleJobConfig(req),
		Enabled:        req.Enabled,
	}
}

// requestToUpdateSchedule converts a ScheduleRequest to a typed UpdateScheduleInput for the DB layer.
// Only non-empty fields are set so that absent values don't overwrite existing data.
func (h *ScheduleHandler) requestToUpdateSchedule(req *ScheduleRequest) db.UpdateScheduleInput {
	input := db.UpdateScheduleInput{
		JobConfig: buildScheduleJobConfig(req),
	}
	if req.Name != "" {
		input.Name = &req.Name
	}
	if req.Type != "" {
		input.JobType = &req.Type
	}
	if req.CronExpr != "" {
		input.CronExpression = &req.CronExpr
	}
	input.Enabled = &req.Enabled
	return input
}

// responseNextRun is when an enabled schedule fires next. The scheduler stores
// next_run only after a run, and a stored one goes stale while the server is
// down, so a missing or past value is computed from the cron expression. A
// disabled schedule does not run, whatever next_run was last stored for it.
func responseNextRun(schedule *db.Schedule, now time.Time) *time.Time {
	if !schedule.Enabled {
		return nil
	}
	if schedule.NextRun != nil && schedule.NextRun.After(now) {
		stored := schedule.NextRun.UTC()
		return &stored
	}
	next, err := services.NextRunAfter(schedule.CronExpression, now)
	if err != nil || next == nil {
		return nil
	}
	// UTC like a stored value, so both read the same.
	utc := next.UTC()
	return &utc
}

// scheduleTimezone is the zone expr is evaluated in: its own TZ= prefix, or
// the scheduler's zone.
func scheduleTimezone(expr string, now time.Time) string {
	if loc := services.ExprLocation(expr); loc != nil {
		return loc.String()
	}
	return services.SchedulerTimezone(now)
}

// scheduleToResponse converts a database schedule to response format.
func (h *ScheduleHandler) scheduleToResponse(schedule *db.Schedule) ScheduleResponse {
	resp := ScheduleResponse{
		ID:          schedule.ID,
		Name:        schedule.Name,
		Description: schedule.Description,
		CronExpr:    schedule.CronExpression,
		Type:        schedule.JobType,
		Enabled:     schedule.Enabled,
		LastRun:     schedule.LastRun,
		CreatedAt:   schedule.CreatedAt,
		UpdatedAt:   schedule.UpdatedAt,
		NetworkName: schedule.NetworkName,

		RunCount:     schedule.RunCount,
		SuccessCount: schedule.SuccessCount,
		ErrorCount:   schedule.ErrorCount,
		LastError:    schedule.LastError,
	}
	if schedule.LastRunDurationMs != nil {
		d := time.Duration(*schedule.LastRunDurationMs) * time.Millisecond
		resp.LastDuration = &d
	}

	resp.NextRun = responseNextRun(schedule, time.Now())
	resp.Timezone = scheduleTimezone(schedule.CronExpression, time.Now())

	// Derive status from enabled + last run info
	switch {
	case !schedule.Enabled:
		resp.Status = scheduleStatusDisabled
	case schedule.LastRun != nil:
		resp.Status = scheduleStatusActive
	default:
		resp.Status = scheduleStatusPending
	}

	applyJobConfigToScheduleResponse(schedule.JobConfig, &resp)

	return resp
}

// applyJobConfigToScheduleResponse extracts optional fields stored in JobConfig
// and populates the corresponding response fields.
func applyJobConfigToScheduleResponse(cfg map[string]interface{}, resp *ScheduleResponse) {
	if cfg == nil {
		return
	}

	if networkID, ok := cfg[scheduleJobConfigNetID]; ok {
		resp.NetworkID = fmt.Sprintf("%v", networkID)
	}
	if v, ok := cfg[scheduleJobConfigRetry].(bool); ok {
		resp.RetryOnError = v
	}
	if v, ok := cfg[scheduleJobConfigMaxRetry].(float64); ok {
		resp.MaxRetries = int(v)
	}
	if v, ok := cfg[scheduleJobConfigNotify].(bool); ok {
		resp.NotifyOnFail = v
	}

	if emails, ok := cfg[scheduleJobConfigEmails].([]interface{}); ok {
		for _, e := range emails {
			if s, ok := e.(string); ok {
				resp.NotifyEmails = append(resp.NotifyEmails, s)
			}
		}
	}
	if tags, ok := cfg[scheduleJobConfigTags].([]interface{}); ok {
		for _, t := range tags {
			if s, ok := t.(string); ok {
				resp.Tags = append(resp.Tags, s)
			}
		}
	}
	if opts, ok := cfg[scheduleJobConfigOptions].(map[string]interface{}); ok {
		resp.Options = make(map[string]string, len(opts))
		for k, v := range opts {
			resp.Options[k] = fmt.Sprintf("%v", v)
		}
	}
	applyJobTargetingToScheduleResponse(cfg, resp)
}

// applyJobTargetingToScheduleResponse copies the settings the scheduler reads
// for a discovery or scan job back onto the response.
func applyJobTargetingToScheduleResponse(cfg map[string]interface{}, resp *ScheduleResponse) {
	if v, ok := cfg[scheduleJobConfigMethod].(string); ok {
		resp.Method = v
	}
	if v, ok := cfg[scheduleJobConfigDetectOS].(bool); ok {
		resp.DetectOS = v
	}
	if v, ok := cfg[scheduleJobConfigLiveHosts].(bool); ok {
		resp.LiveHostsOnly = v
	}
	if v, ok := cfg[scheduleJobConfigProfileID].(string); ok {
		resp.ProfileID = v
	}
	if v, ok := cfg[scheduleJobConfigMaxAge].(float64); ok {
		resp.MaxAgeHours = int(v)
	}
	if v, ok := cfg[scheduleJobConfigDiscover].(bool); ok {
		resp.DiscoverFirst = v
	}
	applySmartScanSettingsToResponse(cfg, resp)
}

// applySmartScanSettingsToResponse copies a smart scan schedule's settings
// back onto the response.
func applySmartScanSettingsToResponse(cfg map[string]interface{}, resp *ScheduleResponse) {
	if v, ok := cfg[scheduleJobConfigScore].(float64); ok {
		resp.ScoreThreshold = int(v)
	}
	if v, ok := cfg[scheduleJobConfigStaleness].(float64); ok {
		resp.MaxStalenessHours = int(v)
	}
	if v, ok := cfg[scheduleJobConfigCIDR].(string); ok {
		resp.NetworkCIDR = v
	}
	if v, ok := cfg[scheduleJobConfigLimit].(float64); ok {
		resp.Limit = int(v)
	}
	if families, ok := cfg[scheduleJobConfigOSFamily].([]interface{}); ok {
		for _, f := range families {
			if name, ok := f.(string); ok {
				resp.OSFamily = append(resp.OSFamily, name)
			}
		}
	}
}

// ScheduleRunResponse confirms that a schedule's run has started.
type ScheduleRunResponse struct {
	ScheduleID uuid.UUID `json:"schedule_id"`
	Status     string    `json:"status" enums:"started"`
	Message    string    `json:"message"`
	Timestamp  time.Time `json:"timestamp"`
	RequestID  string    `json:"request_id"`
}

// RunSchedule handles POST /api/v1/schedules/{id}/run - start a schedule now.
//
//	@Summary	Run schedule now
//	@Description	Start one run of an enabled schedule right away, outside its cron schedule,
//	@Description	with its stored settings. Returns as soon as the run has started.
//	@Tags	Schedules
//	@Produce	json
//	@Param	scheduleId path string true "Schedule ID" format(uuid)
//	@Success	202 {object} ScheduleRunResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "The schedule is disabled or already running"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "No scheduler is running"
//	@Security	ApiKeyAuth
//	@Router	/schedules/{scheduleId}/run [post]
//	@ID	runSchedule
func (h *ScheduleHandler) RunSchedule(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	scheduleID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Running schedule now", "request_id", requestID, "schedule_id", scheduleID)

	if err := h.service.RunSchedule(r.Context(), scheduleID); err != nil {
		h.writeRunScheduleError(w, r, scheduleID, err)
		return
	}

	writeJSON(w, r, http.StatusAccepted, ScheduleRunResponse{
		ScheduleID: scheduleID,
		Status:     "started",
		Message:    "Schedule run started",
		Timestamp:  time.Now().UTC(),
		RequestID:  requestID,
	})
}

// writeRunScheduleError answers a RunSchedule failure with its status code.
// A conflict carries the reason without its error-code prefix.
func (h *ScheduleHandler) writeRunScheduleError(
	w http.ResponseWriter, r *http.Request, scheduleID uuid.UUID, err error,
) {
	var scanErr *errors.ScanError
	switch {
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, fmt.Errorf("schedule not found"))
	case errors.IsConflict(err) && stderrors.As(err, &scanErr):
		writeError(w, r, http.StatusConflict, stderrors.New(scanErr.Message))
	case stderrors.Is(err, services.ErrSchedulerUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, err)
	default:
		h.logger.Error("Failed to run schedule", "request_id", getRequestIDFromContext(r.Context()),
			"schedule_id", scheduleID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to run schedule: %w", err))
	}
}

// ScheduleStateResponse confirms that a schedule was enabled or disabled.
// Schedule is the updated schedule; only enabling returns it.
type ScheduleStateResponse struct {
	ScheduleID uuid.UUID         `json:"schedule_id"`
	Status     string            `json:"status" enums:"enabled,disabled"`
	Message    string            `json:"message"`
	Timestamp  time.Time         `json:"timestamp"`
	RequestID  string            `json:"request_id"`
	Schedule   *ScheduleResponse `json:"schedule,omitempty"`
}

// ScheduleNextRunResponse is when a schedule fires next. NextRun is null when
// the schedule is disabled or its cron expression never fires.
type ScheduleNextRunResponse struct {
	ScheduleID uuid.UUID  `json:"schedule_id"`
	NextRun    *time.Time `json:"next_run" extensions:"x-nullable"`
}

// SchedulePreviewResponse gives the upcoming executions of a proposed
// schedule. Times carry the scheduler zone's UTC offset.
type SchedulePreviewResponse struct {
	NextRun time.Time `json:"next_run" binding:"required"`
	// NextRuns lists the next five executions, starting with NextRun.
	NextRuns []time.Time `json:"next_runs" binding:"required"`
	// Timezone is the zone the scheduler evaluates the expression in.
	Timezone string `json:"timezone" binding:"required"`
}

// PreviewSchedule computes a prospective run in the scheduler's local timezone.
//
// @Summary Preview a cron schedule without saving it
// @Tags Schedules
// @Produce json
// @Param cron_expr query string true "Five-field cron expression"
// @Success 200 {object} SchedulePreviewResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /schedules/preview [get]
// @ID previewSchedule
func (h *ScheduleHandler) PreviewSchedule(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	next, err := services.PreviewCronExpression(r.URL.Query().Get("cron_expr"), now)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	runs, err := services.UpcomingRuns(r.URL.Query().Get("cron_expr"), now, services.PreviewRunCount)
	if err != nil || len(runs) == 0 {
		runs = []time.Time{next}
	}
	writeJSON(w, r, http.StatusOK, SchedulePreviewResponse{
		NextRun:  next,
		NextRuns: runs,
		Timezone: services.RunTimezone(next),
	})
}
