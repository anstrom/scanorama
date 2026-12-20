package handlers

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentificationRequest links an unassigned host to an existing device or to a new one.
type HostIdentificationRequest struct {
	IdentityRevision *int64     `json:"identity_revision" binding:"required" minimum:"0"`
	TargetDeviceID   *uuid.UUID `json:"target_device_id,omitempty"`
	NewDeviceName    string     `json:"new_device_name,omitempty" maxLength:"255"`
	Reason           string     `json:"reason" binding:"required" maxLength:"500"`
}

// HostIdentificationResponse names the device that now holds the host's address.
type HostIdentificationResponse struct {
	DeviceID uuid.UUID `json:"device_id" binding:"required"`
}

// IdentifyHost handles identification of an unassigned current host.
//
// @Summary Link an unassigned host to a device or create one for it
// @Description Supply the identity_revision from the host detail, including zero.
// @Description Specify exactly one destination. target_device_id links the address to an existing device.
// @Description new_device_name creates a device with only that name. MAC claims, observations and manual
// @Description settings stay where they were recorded. An exact retry returns the original device without
// @Description reapplying the change.
// @Tags Hosts
// @Accept json
// @Produce json
// @Param hostId path string true "Host ID" format(uuid)
// @Param body body HostIdentificationRequest true "Reviewed host revision, destination and reason"
// @Success 200 {object} HostIdentificationResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse "Stale review, assigned or retired host, or prior decision"
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{hostId}/identify [post]
// @ID identifyHost
func (h *DeviceHandler) IdentifyHost(w http.ResponseWriter, r *http.Request) {
	host, err := extractUUIDFromPath(r)
	if err != nil || host == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid host ID"))
		return
	}
	var input HostIdentificationRequest
	if err := parseJSON(r, &input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	change := db.HostIdentification{IdentityRevision: input.IdentityRevision,
		TargetDeviceID: input.TargetDeviceID, NewDeviceName: input.NewDeviceName, Reason: input.Reason}
	if err := change.Validate(); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	device, err := h.svc.IdentifyHost(r.Context(), host, change, middleware.DecisionActor(r.Context()))
	if err != nil {
		handleDatabaseError(w, r, err, "identify", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, HostIdentificationResponse{DeviceID: device})
}
