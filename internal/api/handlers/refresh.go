package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/services"
)

type refreshServicer interface {
	Start(context.Context, *uuid.UUID) (services.RefreshStatus, error)
	Status() services.RefreshStatus
	Stop(context.Context) services.RefreshStatus
}

type RefreshHandler struct {
	service refreshServicer
	logger  *slog.Logger
}

func NewRefreshHandler(service refreshServicer, logger *slog.Logger) *RefreshHandler {
	return &RefreshHandler{service, logger}
}

type RefreshRequest struct {
	NetworkID *uuid.UUID `json:"network_id,omitempty" format:"uuid"`
}

// Start begins a refresh.
//
// @Summary Refresh inventory on all active networks or one network
// @Description Discover, then queue Smart Scans until no new stage is needed. Only one refresh may run at a time.
// @Tags Smart Scan
// @Accept json
// @Produce json
// @Param request body RefreshRequest false "Omit for all active networks"
// @Success 202 {object} services.RefreshStatus
// @Failure 400 {object} ErrorResponse "Invalid input or inactive network"
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse "Unknown network"
// @Failure 409 {object} ErrorResponse "Refresh already running"
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /refresh [post]
// @ID startRefresh
func (h *RefreshHandler) Start(w http.ResponseWriter, r *http.Request) {
	req := &RefreshRequest{}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&req)
	if (err != nil && !errors.Is(err, io.EOF)) || req == nil || (req.NetworkID != nil && *req.NetworkID == uuid.Nil) ||
		!errors.Is(decoder.Decode(new(any)), io.EOF) {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("expected an object with an optional network_id UUID"))
		return
	}
	status, err := h.service.Start(r.Context(), req.NetworkID)
	if err != nil {
		handleDatabaseError(w, r, err, "start refresh for", "network", h.logger)
		return
	}
	writeJSON(w, r, http.StatusAccepted, status)
}

// Status reports the current or last run.
//
// @Summary Get inventory refresh status
// @Description The server holds the last run in memory. A restart returns it to idle.
// @Tags Smart Scan
// @Produce json
// @Success 200 {object} services.RefreshStatus
// @Failure 401 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /refresh [get]
// @ID getRefresh
func (h *RefreshHandler) Status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusOK, h.service.Status())
}

// Stop ends the producer without stopping jobs that have already been submitted.
//
// @Summary Stop queuing work for the inventory refresh
// @Tags Smart Scan
// @Produce json
// @Success 200 {object} services.RefreshStatus
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /refresh [delete]
// @ID stopRefresh
func (h *RefreshHandler) Stop(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusOK, h.service.Stop(r.Context()))
}
