package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// DeviceObservationsResponse is one page of retained observations across addresses.
type DeviceObservationsResponse struct {
	Data       []db.DeviceObservation `json:"data"`
	Pagination PaginationInfo         `json:"pagination"`
}

// GetDeviceObservations handles GET /api/v1/devices/{id}/observations.
//
// @Summary List observations for a device
// @Description Returns accepted sightings attributed to this device or its merged predecessors, newest first.
// @Description Includes former addresses and the discovery that established a link. Later assignments
// @Description never add or move past observations. Reports without a device ID stay in host history.
// @Description A single run can report multiple addresses. The combination of host_id, observation_kind
// @Description and run_id identifies a sighting. The host may now belong to a different device.
// @Description Use run_available before linking to a scan or discovery job. Deleting a host removes its sightings.
//
//	@Tags	Devices
//	@Produce	json
//	@Param	id path string true "Device ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} DeviceObservationsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id}/observations [get]
//	@ID	getDeviceObservations
func (h *DeviceHandler) GetDeviceObservations(w http.ResponseWriter, r *http.Request) {
	writeDeviceHistoryPage(h, w, r, h.svc.GetDeviceObservations, "list observations for")
}
