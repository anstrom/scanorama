// Package handlers — device identity endpoints.
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// DeviceHandler handles HTTP requests for device identity management.
type DeviceHandler struct {
	svc     DeviceServicer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewDeviceHandler creates a DeviceHandler.
func NewDeviceHandler(svc DeviceServicer, logger *slog.Logger, m *metrics.Registry) *DeviceHandler {
	return &DeviceHandler{
		svc:     svc,
		logger:  logger.With("handler", "device"),
		metrics: m,
	}
}

// ListDevices handles GET /api/v1/devices.
//
//	@Summary	List devices
//	@Description	Returns devices with address and MAC counts, device tags and any manual type and OS family.
//	@Tags	Devices
//	@Produce	json
//	@Success	200 {object} DeviceListResponse
//	@Failure	401  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices [get]
//	@ID	listDevices
func (h *DeviceHandler) ListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := h.svc.ListDevices(r.Context())
	if err != nil {
		handleDatabaseError(w, r, err, "list", "devices", h.logger)
		return
	}
	if devices == nil {
		devices = make([]db.DeviceSummary, 0)
	}
	writeJSON(w, r, http.StatusOK, DeviceListResponse{Devices: devices})
}

// CreateDevice handles POST /api/v1/devices.
//
//	@Summary	Create device
//	@Description	Creates a new stable device identity record.
//	@Tags	Devices
//	@Accept	json
//	@Produce	json
//	@Param	device body db.CreateDeviceInput  true  "Device name and optional notes"
//	@Success	201 {object} db.Device
//	@Failure	400     {object} ErrorResponse
//	@Failure	401     {object} ErrorResponse
//	@Failure	500     {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices [post]
//	@ID	createDevice
func (h *DeviceHandler) CreateDevice(w http.ResponseWriter, r *http.Request) {
	var input db.CreateDeviceInput
	if err := parseJSON(r, &input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	device, err := h.svc.CreateDevice(r.Context(), input)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		handleDatabaseError(w, r, err, "create", "device", h.logger)
		return
	}
	writeJSON(w, r, http.StatusCreated, device)
}

// GetDevice handles GET /api/v1/devices/{id}.
//
//	@Summary	Get device
//	@Description	Merged devices are read-only. merged_into_device_id identifies the immediate successor.
//	@Description	Devices holding merged history cannot be deleted.
//	@Description	Returns device settings, known MACs, known names and attached hosts.
//
// @Description Device tags and manual classifications are independent of host settings.
//
//	@Tags	Devices
//	@Produce	json
//	@Param	id  path      string  true  "Device ID" format(uuid)
//	@Success	200 {object} db.DeviceDetail
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id} [get]
//	@ID	getDevice
func (h *DeviceHandler) GetDevice(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	detail, err := h.svc.GetDeviceDetail(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "device", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, detail)
}

// UpdateDevice handles PUT /api/v1/devices/{id}.
//
//	@Summary	Update device
//	@Failure	409 {object} ErrorResponse "Device merge history prevents this change"
//	@Description	Updates device settings without changing attached addresses or their scan exclusions.
//
// @Description Omit a setting to keep it. Send tags as an empty array to clear them.
// @Description Supply manual_device_type with its optional reason, or manual_os_family with its
// @Description optional name, version and reason. Each choice replaces all details in its group.
// @Description Send "unset" for either choice to clear that group. "unknown" is a manual device type.
//
//	@Tags	Devices
//	@Accept	json
//	@Produce	json
//	@Param	id      path      string               true  "Device ID" format(uuid)
//	@Param	device body db.UpdateDeviceInput  true  "Fields to update"
//	@Success	200 {object} db.Device
//	@Failure	400     {object} ErrorResponse
//	@Failure	401     {object} ErrorResponse
//	@Failure	404     {object} ErrorResponse
//	@Failure	500     {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id} [put]
//	@ID	updateDevice
func (h *DeviceHandler) UpdateDevice(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var input db.UpdateDeviceInput
	if err := parseJSON(r, &input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := validateDeviceUpdate(&input); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	device, err := h.svc.UpdateDevice(r.Context(), id, input)
	if err != nil {
		handleDatabaseError(w, r, err, "update", "device", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, device)
}

// DeleteDevice handles DELETE /api/v1/devices/{id}.
//
//	@Summary	Delete device
//	@Failure	409 {object} ErrorResponse "Device merge history prevents this change"
//	@Description	Removes a device. Attached hosts have their device_id set to NULL.
//	@Tags	Devices
//	@Param	id  path      string  true  "Device ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id} [delete]
//	@ID	deleteDevice
func (h *DeviceHandler) DeleteDevice(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.DeleteDevice(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", "device", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AttachHost handles POST /api/v1/devices/{id}/hosts/{host_id}.
//
//	@Summary	Attach host to device
//	@Description	Link an unassigned host. Repeating the same link succeeds. Detach before changing devices.
//	@Tags	Devices
//	@Param	id       path  string  true  "Device ID" format(uuid)
//	@Param	host_id  path  string  true  "Host ID"   format(uuid)
//	@Success	204 "Successfully attached"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "Host already linked to a different device or destination merged"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id}/hosts/{host_id} [post]
//	@ID	attachHost
func (h *DeviceHandler) AttachHost(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	deviceID, err := uuid.Parse(vars["id"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	hostID, err := uuid.Parse(vars["host_id"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.AttachHost(r.Context(), deviceID, hostID); err != nil {
		handleDatabaseError(w, r, err, "attach", "host", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DetachHost handles DELETE /api/v1/devices/{id}/hosts/{host_id}.
//
//	@Summary	Detach host from device
//	@Description	Removes the association between a host and its device.
//	@Tags	Devices
//	@Param	id       path  string  true  "Device ID" format(uuid)
//	@Param	host_id  path  string  true  "Host ID"   format(uuid)
//	@Success	204 "Successfully detached"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/{id}/hosts/{host_id} [delete]
//	@ID	detachHost
func (h *DeviceHandler) DetachHost(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	deviceID, err := uuid.Parse(vars["id"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	hostID, err := uuid.Parse(vars["host_id"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.DetachHost(r.Context(), deviceID, hostID); err != nil {
		handleDatabaseError(w, r, err, "detach", "host", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AcceptSuggestion handles POST /api/v1/devices/suggestions/{id}/accept.
//
//	@Summary	Accept device suggestion
//	@Description	Links the host to the device and records the decision. Exact retries have no effect.
//	@Tags	Devices
//	@Param	id  path  string  true  "Suggestion ID" format(uuid)
//	@Success	204 "Successfully accepted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse "Unknown or stale suggestion"
//	@Failure	409 {object} ErrorResponse "Host already linked or suggestion resolved differently"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/suggestions/{id}/accept [post]
//	@ID	acceptDeviceSuggestion
func (h *DeviceHandler) AcceptSuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.AcceptSuggestion(r.Context(), id, middleware.DecisionActor(r.Context())); err != nil {
		handleDatabaseError(w, r, err, "accept", "suggestion", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DismissSuggestion handles POST /api/v1/devices/suggestions/{id}/dismiss.
//
//	@Summary	Dismiss device suggestion
//	@Description	Keeps the host separate until the match reason changes. Exact retries have no effect.
//	@Tags	Devices
//	@Param	id  path  string  true  "Suggestion ID" format(uuid)
//	@Success	204 "Successfully dismissed"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse "Unknown or stale suggestion"
//	@Failure	409 {object} ErrorResponse "Suggestion resolved differently"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/suggestions/{id}/dismiss [post]
//	@ID	dismissDeviceSuggestion
func (h *DeviceHandler) DismissSuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.DismissSuggestion(r.Context(), id, middleware.DecisionActor(r.Context())); err != nil {
		handleDatabaseError(w, r, err, "dismiss", "suggestion", h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeviceListResponse is the body of GET /devices.
type DeviceListResponse struct {
	Devices []db.DeviceSummary `json:"devices"`
}
