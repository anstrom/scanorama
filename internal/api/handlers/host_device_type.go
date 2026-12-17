package handlers

import (
	"net/http"
)

// ReclassifyDeviceType handles POST /api/v1/hosts/{id}/device-type/reclassify.
//
//	@Summary	Reclassify a host's device type now
//	@Description	Re-run the device type classifier on the host's stored signals and save the inferred type,
//	@Description	confidence and evidence. A host whose type is set manually is left alone (409): clear the
//	@Description	override first.
//	@Tags	Hosts
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{id}/device-type/reclassify [post]
//	@ID	reclassifyHostDeviceType
func (h *HostHandler) ReclassifyDeviceType(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	host, err := h.service.ReclassifyDeviceType(r.Context(), hostID)
	if err != nil {
		handleDatabaseError(w, r, err, "reclassify", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, h.hostToResponse(host))
}
