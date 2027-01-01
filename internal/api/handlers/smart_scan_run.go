package handlers

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

type smartRunServicer interface {
	Start(context.Context, uuid.UUID) (services.SmartRunResponse, error)
	Latest(context.Context, uuid.UUID) (services.SmartRunResponse, error)
	Stop(context.Context, uuid.UUID) (services.SmartRunResponse, error)
}

type SmartRunHandler struct {
	service smartRunServicer
	logger  *slog.Logger
}

func NewSmartRunHandler(service smartRunServicer, logger *slog.Logger) *SmartRunHandler {
	return &SmartRunHandler{service: service, logger: logger}
}

// Start starts one full Smart Scan of a host.
//
// @Summary Start a Smart Scan run
// @Tags Smart Scan
// @Produce json
// @Param id path string true "Host UUID" format(uuid)
// @Success 202 {object} services.SmartRunResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [post]
// @ID startSmartScanRun
func (h *SmartRunHandler) Start(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusAccepted, h.service.Start)
}

// Latest gets the current or most recent run of one host.
//
// @Summary Get the latest Smart Scan run
// @Tags Smart Scan
// @Produce json
// @Param id path string true "Host UUID" format(uuid)
// @Success 200 {object} services.SmartRunResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [get]
// @ID getSmartScanRun
func (h *SmartRunHandler) Latest(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusOK, h.service.Latest)
}

// Stop stops the active run of one host and returns its latest report.
//
// @Summary Stop a Smart Scan run
// @Tags Smart Scan
// @Produce json
// @Param id path string true "Host UUID" format(uuid)
// @Success 200 {object} services.SmartRunResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [delete]
// @ID stopSmartScanRun
func (h *SmartRunHandler) Stop(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusOK, h.service.Stop)
}

func (h *SmartRunHandler) respond(w http.ResponseWriter, r *http.Request, status int,
	call func(context.Context, uuid.UUID) (services.SmartRunResponse, error),
) {
	id, err := parseHostID(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	run, err := call(r.Context(), id)
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, r, status, run)
	case errors.IsCode(err, errors.CodeValidation):
		writeError(w, r, http.StatusBadRequest, err)
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, err)
	case errors.IsConflict(err):
		writeError(w, r, http.StatusConflict, err)
	default:
		handleInternalError(w, r, h.logger, err, "Smart Scan run request failed", "host_id", id)
	}
}
