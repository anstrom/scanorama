package handlers

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
)

type DeviceAddressCorrectionRequest struct {
	AssignmentID     uuid.UUID  `json:"assignment_id" binding:"required"`
	IdentityRevision *int64     `json:"identity_revision" binding:"required" minimum:"0"`
	TargetDeviceID   *uuid.UUID `json:"target_device_id,omitempty"`
	NewDeviceName    string     `json:"new_device_name,omitempty" maxLength:"255"`
	Reason           string     `json:"reason" binding:"required" maxLength:"500"`
}

type DeviceAddressCorrectionResponse struct {
	DeviceID uuid.UUID `json:"device_id" binding:"required"`
}

// CorrectDeviceAddress handles a correction of an open device assignment.
//
// @Summary Move an address to another device or split it onto a new one
// @Description Supply the open assignment ID and identity_revision from address-assignments, including zero.
// @Description Specify exactly one destination. target_device_id moves the address to an existing device.
// @Description new_device_name creates a device without copying manual settings. Address settings stay with
// @Description the host. An exclusively owned current MAC moves with it. Earlier observations retain their
// @Description original device. An exact retry returns the original destination without reapplying the change.
// @Tags Devices
// @Accept json
// @Produce json
// @Param id path string true "Source device ID" format(uuid)
// @Param host_id path string true "Host ID" format(uuid)
// @Param body body DeviceAddressCorrectionRequest true "Reviewed assignment and reason"
// @Success 200 {object} DeviceAddressCorrectionResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse "Stale review, conflicting ownership or prior decision"
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /devices/{id}/hosts/{host_id}/correct [post]
// @ID correctDeviceAddress
func (h *DeviceHandler) CorrectDeviceAddress(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	source, err := uuid.Parse(vars["id"])
	host, hostErr := uuid.Parse(vars["host_id"])
	if err != nil || hostErr != nil || source == uuid.Nil || host == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid device or host ID"))
		return
	}
	var input DeviceAddressCorrectionRequest
	if err := parseJSON(r, &input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	change := db.DeviceAddressCorrection{AssignmentID: input.AssignmentID, IdentityRevision: input.IdentityRevision,
		TargetDeviceID: input.TargetDeviceID, NewDeviceName: input.NewDeviceName, Reason: input.Reason}
	if err := change.Validate(source); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	target, err := h.svc.CorrectDeviceAddress(r.Context(), source, host, change, middleware.DecisionActor(r.Context()))
	if err != nil {
		handleDatabaseError(w, r, err, "correct", "device assignment", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, DeviceAddressCorrectionResponse{DeviceID: target})
}
