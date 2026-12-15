// Package handlers - Smart Scan HTTP adapter.
// Thin HTTP layer over services.SmartScanService.
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// smartScanServicer is the service interface consumed by SmartScanHandler.
type smartScanServicer interface {
	GetSuggestions(ctx context.Context, networkCIDR string) (*services.SuggestionSummary, error)
	GetProfileRecommendations(ctx context.Context) ([]services.ProfileRecommendation, error)
	EvaluateHostByID(ctx context.Context, hostID uuid.UUID) (*services.ScanStage, error)
	QueueSmartScan(ctx context.Context, hostID uuid.UUID) (uuid.UUID, error)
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
func (h *SmartScanHandler) GetSuggestions(w http.ResponseWriter, r *http.Request) {
	networkCIDR := strings.TrimSpace(r.URL.Query().Get("network_cidr"))
	if networkCIDR != "" && !isIPOrCIDR(networkCIDR) {
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("network_cidr %q is not an IP address or CIDR range", networkCIDR))
		return
	}
	summary, err := h.service.GetSuggestions(r.Context(), networkCIDR)
	if err != nil {
		h.logger.Error("Failed to get smart scan suggestions", "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, r, http.StatusOK, summary)
}

// EvaluateHost handles GET /api/v1/smart-scan/hosts/{id}/stage.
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
		h.logger.Error("Failed to evaluate host stage", "host_id", hostID, "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, r, http.StatusOK, stage)
}

// TriggerHost handles POST /api/v1/smart-scan/hosts/{id}/trigger.
func (h *SmartScanHandler) TriggerHost(w http.ResponseWriter, r *http.Request) {
	hostID, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	scanID, err := h.service.QueueSmartScan(r.Context(), hostID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		h.logger.Error("Failed to trigger smart scan", "host_id", hostID, "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
		return
	}

	resp := triggerHostResponse{HostID: hostID.String()}
	if scanID == uuid.Nil {
		resp.Queued = false
		resp.Message = "no scan needed — host knowledge is sufficient"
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
// It unconditionally queues an identity_enrichment scan for the host —
// bypassing the usual "does the host need this?" evaluation because the
// user asked explicitly via the Identity tab's "Refresh identity now" button.
func (h *SmartScanHandler) RefreshIdentity(w http.ResponseWriter, r *http.Request) {
	hostID, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	scanID, err := h.service.QueueIdentityEnrichment(r.Context(), hostID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		h.logger.Error("Failed to refresh host identity", "host_id", hostID, "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, r, http.StatusAccepted, triggerHostResponse{
		HostID: hostID.String(),
		Queued: true,
		ScanID: scanID.String(),
	})
}

// TriggerBatch handles POST /api/v1/smart-scan/trigger-batch.
func (h *SmartScanHandler) TriggerBatch(w http.ResponseWriter, r *http.Request) {
	var req triggerBatchRequest
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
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
		HostIDs:     hostIDs,
		NetworkCIDR: req.NetworkCIDR,
		OSFamily:    req.OSFamily,
		Limit:       req.Limit,
	})
	if err != nil {
		h.logger.Error("Failed to queue batch smart scan", "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, r, http.StatusAccepted, result)
}

type triggerBatchRequest struct {
	Stage       string   `json:"stage"`
	HostIDs     []string `json:"host_ids"`
	NetworkCIDR string   `json:"network_cidr"`
	OSFamily    string   `json:"os_family"`
	Limit       int      `json:"limit"`
}

// GetProfileRecommendations handles GET /api/v1/smart-scan/profile-recommendations.
func (h *SmartScanHandler) GetProfileRecommendations(w http.ResponseWriter, r *http.Request) {
	recs, err := h.service.GetProfileRecommendations(r.Context())
	if err != nil {
		h.logger.Error("Failed to get profile recommendations", "error", err)
		writeError(w, r, http.StatusInternalServerError, err)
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
