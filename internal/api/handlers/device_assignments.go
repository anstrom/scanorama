package handlers

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// DeviceAssignmentsResponse is one page of the device's IP assignment history.
type DeviceAssignmentsResponse struct {
	Data       []db.DeviceAddressAssignment `json:"data"`
	Pagination PaginationInfo               `json:"pagination"`
}

// GetDeviceAssignments handles GET /api/v1/devices/{id}/address-assignments.
//
//	@Summary	List IP assignments for a device
//	@Description	Includes merged predecessors. recorded_device_id identifies the original device.
//	@Description	Current links precede past links. Each group is ordered by recording time, newest first.
//	@Description	Networks are snapshots at recording time. Missing linked_at means the link predates tracking.
//	@Description	Times cover retained sightings for the recorded device during the assignment.
//	@Description	When present, automatic_link explains the original link using two discovery snapshots.
//	@Description	The reports may predate the link. Missing evidence leaves the origin of a link unspecified.
//	@Description	The earlier address and run IDs are historical references and may no longer be available.
//	@Description	Only use host_id for navigation when host_available is true.
//	@Tags	Devices
//	@Produce	json
//	@Param	id path string true "Device ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} DeviceAssignmentsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id}/address-assignments [get]
//	@ID	getDeviceAssignments
func (h *DeviceHandler) GetDeviceAssignments(w http.ResponseWriter, r *http.Request) {
	writeDeviceHistoryPage(h, w, r, h.svc.GetDeviceAssignments, "list address assignments for")
}

func writeDeviceHistoryPage[T any](
	h *DeviceHandler, w http.ResponseWriter, r *http.Request,
	get func(context.Context, uuid.UUID, int, int) ([]T, int64, error), operation string,
) {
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
	data, total, err := get(r.Context(), id, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, operation, "device", h.logger)
		return
	}
	if data == nil {
		data = make([]T, 0)
	}
	writePaginatedResponse(w, r, data, params, total)
}
