package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// DeviceServiceHistoryResponse is one page of open ports across addresses.
type DeviceServiceHistoryResponse struct {
	Data       []db.DeviceServiceRecord `json:"data"`
	Pagination PaginationInfo           `json:"pagination"`
}

// GetDeviceServiceHistory handles GET /api/v1/devices/{id}/service-history.
//
// @Summary List service history for a device
// @Description Includes merged predecessors. recorded_device_id identifies the original device.
// @Description One row per open port on each retained scan attributed to this device or its merged predecessors.
// @Description Includes former addresses and unnamed ports, newest scans first. Later links never transfer history.
// @Description Deleting a scan or host removes its port results. This history does not indicate current availability.
//
//	@Tags	Devices
//	@Produce	json
//	@Param	id path string true "Device ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} DeviceServiceHistoryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id}/service-history [get]
//	@ID	getDeviceServiceHistory
func (h *DeviceHandler) GetDeviceServiceHistory(w http.ResponseWriter, r *http.Request) {
	writeDeviceHistoryPage(h, w, r, h.svc.GetDeviceServiceHistory, "list service history for")
}
