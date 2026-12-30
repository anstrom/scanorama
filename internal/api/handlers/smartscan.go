// Package handlers - Smart Scan HTTP adapter.
// Thin HTTP layer over services.SmartScanService.
package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// smartScanServicer is the service interface consumed by SmartScanHandler.
type smartScanServicer interface {
	GetSuggestions(ctx context.Context, networkCIDR string) (*services.SuggestionSummary, error)
	GetProfileRecommendations(ctx context.Context) ([]services.ProfileRecommendation, error)
	EvaluateHostByID(ctx context.Context, hostID uuid.UUID) (*services.ScanStage, error)
	QueueSmartScan(ctx context.Context, hostID uuid.UUID) (uuid.UUID, string, error)
	QueueIdentityEnrichment(ctx context.Context, hostID uuid.UUID) (uuid.UUID, error)
	QueueBatch(ctx context.Context, filter services.BatchFilter) (*services.BatchResult, error)
}

// SmartScanHandler handles Smart Scan API endpoints.
type SmartScanHandler struct {
	service smartScanServicer
	logger  *slog.Logger
}

// NewSmartScanHandler creates a new SmartScanHandler.
func NewSmartScanHandler(svc *services.SmartScanService, logger *slog.Logger) *SmartScanHandler {
	return &SmartScanHandler{
		service: svc,
		logger:  logger.With("handler", "smart_scan"),
	}
}

// GetSuggestions handles GET /api/v1/smart-scan/suggestions.
//
//	@Summary	Get Smart Scan suggestions
//	@Description	Returns counts of hosts in each knowledge-gap category, fleet-wide or, with
//	@Description	network_cidr, for hosts within that CIDR (a bare IP matches one host).
//	@Tags	Smart Scan
//	@Produce	json
//	@Param	network_cidr query string false "Only count hosts within this CIDR or IP, e.g. 192.168.1.0/24"
//	@Success	200 {object} services.SuggestionSummary
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/suggestions [get]
//	@ID	getSmartScanSuggestions
func (h *SmartScanHandler) GetSuggestions(w http.ResponseWriter, r *http.Request) {
	networkCIDR := strings.TrimSpace(r.URL.Query().Get("network_cidr"))
	if networkCIDR != "" && !isIPOrCIDR(networkCIDR) {
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("network_cidr %q is not an IP address or CIDR range", networkCIDR))
		return
	}
	summary, err := h.service.GetSuggestions(r.Context(), networkCIDR)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to get smart scan suggestions")
		return
	}
	writeJSON(w, r, http.StatusOK, summary)
}

// EvaluateHost handles GET /api/v1/smart-scan/hosts/{id}/stage.
//
//	@Summary	Evaluate next scan stage for a host
//	@Description	Returns the recommended next scan stage for the specified host.
//	@Tags	Smart Scan
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Success	200 {object} services.ScanStage
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/hosts/{id}/stage [get]
//	@ID	evaluateHostStage
func (h *SmartScanHandler) EvaluateHost(w http.ResponseWriter, r *http.Request) {
	hostID, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Load host so EvaluateHost can inspect its fields.
	stage, err := h.service.EvaluateHostByID(r.Context(), hostID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to evaluate host stage", "host_id", hostID)
		return
	}
	writeJSON(w, r, http.StatusOK, stage)
}

// TriggerHost handles POST /api/v1/smart-scan/hosts/{id}/trigger.
//
//	@Summary	Trigger Smart Scan for a host
//	@Description	Evaluates the host's knowledge gaps and queues the appropriate scan.
//	@Description	Returns 409 when the host is gone, ignored or covered by a network exclusion, or when
//	@Description	another host has taken over its address.
//	@Tags	Smart Scan
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Success	202 {object} triggerHostResponse
//	@Success	200 {object} triggerHostResponse "No action needed"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/hosts/{id}/trigger [post]
//	@ID	triggerSmartScan
func (h *SmartScanHandler) TriggerHost(w http.ResponseWriter, r *http.Request) {
	hostID, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	scanID, reason, err := h.service.QueueSmartScan(r.Context(), hostID)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to trigger smart scan", "host_id", hostID)
		return
	}

	resp := triggerHostResponse{HostID: hostID.String()}
	if scanID == uuid.Nil {
		resp.Queued = false
		resp.Message = reason
		writeJSON(w, r, http.StatusOK, resp)
		return
	}
	resp.Queued = true
	resp.ScanID = scanID.String()
	writeJSON(w, r, http.StatusAccepted, resp)
}

type triggerHostResponse struct {
	HostID  string `json:"host_id"`
	Queued  bool   `json:"queued"`
	ScanID  string `json:"scan_id,omitempty"`
	Message string `json:"message,omitempty"`
}

// RefreshIdentity handles POST /api/v1/smart-scan/hosts/{id}/refresh-identity.
// It requests an identity_enrichment scan for the host —
// bypassing the usual "does the host need this?" evaluation because the
// user asked explicitly via the Identity tab's "Refresh identity now" button.
//
//	@Summary	Refresh host identity
//	@Description	Queues an identity_enrichment scan for a host, probing mDNS/SNMP/DNS/TLS surfaces so post-scan
//	@Description	enrichment can fill in name signals. Runs even when the host already has a usable name.
//	@Description	Returns 409 when the host is gone, ignored or covered by a network exclusion, or when
//	@Description	another host has taken its address. Also returns 409 if identity enrichment is queued or running.
//	@Tags	Smart Scan
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Success	202 {object} triggerHostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/hosts/{id}/refresh-identity [post]
//	@ID	refreshHostIdentity
func (h *SmartScanHandler) RefreshIdentity(w http.ResponseWriter, r *http.Request) {
	hostID, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	scanID, err := h.service.QueueIdentityEnrichment(r.Context(), hostID)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to refresh host identity", "host_id", hostID)
		return
	}

	writeJSON(w, r, http.StatusAccepted, triggerHostResponse{
		HostID: hostID.String(),
		Queued: true,
		ScanID: scanID.String(),
	})
}

// TriggerBatch handles POST /api/v1/smart-scan/trigger-batch.
//
//	@Summary	Batch trigger Smart Scan
//	@Description	Queues smart scans for the eligible hosts matching the filter, at most limit of them
//	@Description	(default 50, max 500). Returns 400 when limit is below 1 or above 500.
//	@Description	Hosts whose address another host has taken over are skipped, with the reason in details.
//	@Tags	Smart Scan
//	@Accept	json
//	@Produce	json
//	@Param	body body triggerBatchRequest false "Batch filter"
//	@Success	202 {object} services.BatchResult
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	413 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/trigger-batch [post]
//	@ID	triggerSmartScanBatch
func (h *SmartScanHandler) TriggerBatch(w http.ResponseWriter, r *http.Request) {
	var req triggerBatchRequest
	if err := parseOptionalJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if err := scanning.ValidateTargetFamilies(req.NetworkCIDR); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	limit, err := batchLimit(req.Limit)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	hostIDs := make([]uuid.UUID, 0, len(req.HostIDs))
	for _, s := range req.HostIDs {
		id, err := uuid.Parse(s)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		hostIDs = append(hostIDs, id)
	}

	result, err := h.service.QueueBatch(r.Context(), services.BatchFilter{
		Stage:       req.Stage,
		ExcludeSlow: req.ExcludeSlow,
		HostIDs:     hostIDs,
		NetworkCIDR: req.NetworkCIDR,
		OSFamily:    req.OSFamily,
		Limit:       limit,
	})
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to queue batch smart scan")
		return
	}
	writeJSON(w, r, http.StatusAccepted, result)
}

type triggerBatchRequest struct {
	ExcludeSlow bool `json:"exclude_slow,omitempty"`
	// Stage limits the batch to one stage; empty runs standard gap stages
	// (full_tcp is opt-in and only runs in a batch when explicitly requested).
	Stage       string   `json:"stage" enums:"os_detection,port_expansion,service_scan,identity_enrichment,device_identification,full_tcp,refresh"` //nolint:lll // swagger enum list
	HostIDs     []string `json:"host_ids"`
	NetworkCIDR string   `json:"network_cidr"`
	OSFamily    string   `json:"os_family"`
	// Limit caps the number of hosts queued. Omitted, it is 50.
	Limit *int `json:"limit,omitempty" minimum:"1" maximum:"500"`
}

// batchLimit returns the requested batch limit, or the default when none was
// sent. A limit outside 1..services.MaxBatchLimit is an error: 0 or a negative
// value must not mean "every eligible host".
func batchLimit(limit *int) (int, error) {
	if limit == nil {
		return services.DefaultBatchLimit, nil
	}
	if *limit < 1 || *limit > services.MaxBatchLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", services.MaxBatchLimit)
	}
	return *limit, nil
}

// GetProfileRecommendations handles GET /api/v1/smart-scan/profile-recommendations.
//
//	@Summary	Get profile recommendations
//	@Description	Returns OS family profiles for hosts eligible for a default port expansion batch.
//	@Tags	smart-scan
//	@Produce	json
//	@Success	200 {array} services.ProfileRecommendation
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/profile-recommendations [get]
//	@ID	getProfileRecommendations
func (h *SmartScanHandler) GetProfileRecommendations(w http.ResponseWriter, r *http.Request) {
	recs, err := h.service.GetProfileRecommendations(r.Context())
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to get profile recommendations")
		return
	}
	if recs == nil {
		recs = []services.ProfileRecommendation{}
	}
	writeJSON(w, r, http.StatusOK, recs)
}

// parseHostID extracts the host UUID from the path variable {id}.
func parseHostID(r *http.Request) (uuid.UUID, error) {
	vars := mux.Vars(r)
	raw, ok := vars["id"]
	if !ok || raw == "" {
		return uuid.Nil, errors.NewScanError(errors.CodeValidation, "missing host id")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, errors.NewScanError(errors.CodeValidation, "invalid host id")
	}
	return id, nil
}

// isIPOrCIDR reports whether s is an IP address or a CIDR range.
func isIPOrCIDR(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	_, _, err := net.ParseCIDR(s)
	return err == nil
}
