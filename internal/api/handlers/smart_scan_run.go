package handlers

import (
	"context"
	stderrors "errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

type smartRunServicer interface {
	Start(context.Context, uuid.UUID) (services.SmartRunResponse, error)
	Latest(context.Context, uuid.UUID) (services.SmartRunResponse, error)
	Get(ctx context.Context, host, run uuid.UUID) (services.SmartRunResponse, error)
	Stop(ctx context.Context, host, run uuid.UUID) (services.SmartRunResponse, error)
}

// SmartRunConflict says why a run was not started or stopped.
type SmartRunConflict struct {
	ErrorResponse
	Reason string `json:"reason" validate:"required" enums:"run_active,run_limit,host_unavailable,run_replaced"`
	// RunID is the active run for run_active, and the newer run for run_replaced.
	RunID *uuid.UUID `json:"run_id,omitempty"`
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
// @Failure 409 {object} SmartRunConflict
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [post]
// @ID startSmartScanRun
func (h *SmartRunHandler) Start(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusAccepted, h.service.Start)
}

// Latest gets the current or most recent run of one host, or the run in run_id.
//
// @Summary Get the latest Smart Scan run, or a given one
// @Description Without run_id, answers 204 for a host that never had a run.
// @Description With it, answers 404 if the host has no such run or its report is no longer stored.
// @Tags Smart Scan
// @Produce json
// @Param id path string true "Host UUID" format(uuid)
// @Param run_id query string false "UUID of a run of this host; the latest one without it" format(uuid)
// @Success 200 {object} services.SmartRunResponse
// @Success 204 "The host never had a run"
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [get]
// @ID getSmartScanRun
func (h *SmartRunHandler) Latest(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("run_id") {
		h.respondRun(w, r, h.service.Get)
		return
	}
	h.respond(w, r, http.StatusOK, h.service.Latest)
}

// Stop stops the given run of one host and returns its report.
//
// @Summary Stop a Smart Scan run
// @Description Answers 409 and stops nothing when another run has taken the place of the given one.
// @Tags Smart Scan
// @Produce json
// @Param id path string true "Host UUID" format(uuid)
// @Param run_id query string true "UUID of the run to stop" format(uuid)
// @Success 200 {object} services.SmartRunResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} SmartRunConflict
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /smart-scan/hosts/{id}/run [delete]
// @ID stopSmartScanRun
func (h *SmartRunHandler) Stop(w http.ResponseWriter, r *http.Request) {
	h.respondRun(w, r, h.service.Stop)
}

// respondRun answers with what call does with the run in run_id.
func (h *SmartRunHandler) respondRun(w http.ResponseWriter, r *http.Request,
	call func(ctx context.Context, host, run uuid.UUID) (services.SmartRunResponse, error),
) {
	h.respond(w, r, http.StatusOK, func(ctx context.Context, host uuid.UUID) (services.SmartRunResponse, error) {
		run, err := uuid.Parse(r.URL.Query().Get("run_id"))
		if err != nil {
			return services.SmartRunResponse{}, errors.NewScanError(errors.CodeValidation, "run_id must be a UUID")
		}
		return call(ctx, host, run)
	})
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
	var conflict *services.SmartRunConflictError
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, r, status, run)
	case stderrors.Is(err, db.ErrNoSmartRun):
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	case errors.IsCode(err, errors.CodeValidation):
		writeError(w, r, http.StatusBadRequest, err)
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, err)
	case stderrors.As(err, &conflict):
		body := SmartRunConflict{
			ErrorResponse: ErrorResponse{
				Error: http.StatusText(http.StatusConflict), Message: conflict.Message,
				Timestamp: time.Now().UTC(), RequestID: getRequestIDFromContext(r.Context()),
			},
			Reason: conflict.Reason,
		}
		if conflict.RunID != uuid.Nil {
			body.RunID = &conflict.RunID
		}
		writeJSON(w, r, http.StatusConflict, body)
	case errors.IsConflict(err):
		writeError(w, r, http.StatusConflict, err)
	default:
		handleInternalError(w, r, h.logger, err, "Smart Scan run request failed", "host_id", id)
	}
}
