package handlers

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
)

// DeviceMergeConfirmation confirms a merge the operator reviewed.
type DeviceMergeConfirmation struct {
	EvidenceVersion string `json:"evidence_version" binding:"required" minLength:"64" maxLength:"64"`
	Reason          string `json:"reason" binding:"required" maxLength:"500"`
}

// mergeDeviceIDs reads the source and target device IDs from the path.
func mergeDeviceIDs(r *http.Request) (source, target uuid.UUID, err error) {
	vars := mux.Vars(r)
	source, srcErr := uuid.Parse(vars["id"])
	target, dstErr := uuid.Parse(vars["target_id"])
	if srcErr != nil || dstErr != nil || source == uuid.Nil || target == uuid.Nil {
		return uuid.Nil, uuid.Nil, errors.New("invalid source or target device ID")
	}
	if source == target {
		return uuid.Nil, uuid.Nil, errors.New("target device must differ from the source device")
	}
	return source, target, nil
}

// PreviewDeviceMerge shows what merging one device into another would change.
//
// @Summary Preview merging a device into another
// @Description Reads both devices without changing anything. The target keeps its ID and name and gains the
// @Description source's current addresses, known MACs and names. result shows the target's settings after the
// @Description merge; a merge is refused while conflicts names any setting group. Send evidence_version back
// @Description to confirm the merge of exactly the state shown.
// @Tags Devices
// @Produce json
// @Param id path string true "Source device ID" format(uuid)
// @Param target_id path string true "Target device ID" format(uuid)
// @Success 200 {object} db.DeviceMergePreview
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse "A device is already merged or unnamed"
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /devices/{id}/merge/{target_id} [get]
// @ID previewDeviceMerge
func (h *DeviceHandler) PreviewDeviceMerge(w http.ResponseWriter, r *http.Request) {
	source, target, err := mergeDeviceIDs(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	preview, err := h.svc.PreviewDeviceMerge(r.Context(), source, target)
	if err != nil {
		handleDatabaseError(w, r, err, "preview", "device merge", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, preview)
}

// MergeDevices merges one device into another after review.
//
// @Summary Merge a device into another
// @Description Supply evidence_version from the merge preview and a reason. The source is retired into the
// @Description target and stays readable, linked through merged_into_device_id. Its history stays recorded
// @Description under the source. An exact retry succeeds without writing again; any change since the preview
// @Description returns 409 and needs a fresh review.
// @Tags Devices
// @Accept json
// @Param id path string true "Source device ID" format(uuid)
// @Param target_id path string true "Target device ID" format(uuid)
// @Param body body DeviceMergeConfirmation true "Reviewed evidence version and reason"
// @Success 204
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse "Stale review, setting conflicts, kept separate or prior decision"
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /devices/{id}/merge/{target_id} [post]
// @ID mergeDevices
func (h *DeviceHandler) MergeDevices(w http.ResponseWriter, r *http.Request) {
	source, target, err := mergeDeviceIDs(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var input DeviceMergeConfirmation
	if err := parseJSON(r, &input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	change := db.DeviceMergeRequest{EvidenceVersion: input.EvidenceVersion, Reason: input.Reason}
	if err := change.Validate(source, target); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.MergeDevices(r.Context(), source, target, change,
		middleware.DecisionActor(r.Context())); err != nil {
		handleDatabaseError(w, r, err, "merge", "device", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
