package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// DeviceDecisionsResponse is a page of decisions about a host's suggested device links.
type DeviceDecisionsResponse struct {
	Data       []db.DeviceDecision `json:"data"`
	Pagination PaginationInfo      `json:"pagination"`
}

// GetDeviceDecisions handles GET /api/v1/hosts/{id}/device-decisions.
//
//	@Summary	List device suggestion decisions for a host
//	@Description	List decisions newest first. Only the reviewer's authentication method is public.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} DeviceDecisionsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/device-decisions [get]
//	@ID	getDeviceDecisions
func (h *DeviceHandler) GetDeviceDecisions(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	data, total, err := h.svc.GetDeviceDecisions(r.Context(), id, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "get device decisions for", entityTypeHost, h.logger)
		return
	}
	if data == nil {
		data = make([]db.DeviceDecision, 0)
	}
	writeJSON(w, r, http.StatusOK, DeviceDecisionsResponse{
		Data:       data,
		Pagination: newPaginationInfo(params, total),
	})
}
