package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// DeviceAddress always links to the original editable host. Only the detail
// response includes open services, scoped to this address.
type DeviceAddress struct {
	ID        string         `json:"id" validate:"required"`
	IPAddress string         `json:"ip_address" validate:"required"`
	Status    string         `json:"status" validate:"required"`
	Ports     *[]db.PortInfo `json:"ports,omitempty"`
}

func (resp *HostResponse) device(h *db.Host, order []string) {
	if h.Device == nil {
		return
	}
	name := services.HostDisplayName(h, order)
	resp.DisplayName, resp.DisplayNameSource = name.Name, string(name.Source)
	for _, m := range h.Device.Members {
		addr := DeviceAddress{ID: m.ID.String(), IPAddress: m.IPAddress.String(), Status: m.Status}
		if m.Ports != nil {
			addr.Ports = &m.Ports
		}
		resp.Addresses = append(resp.Addresses, addr)
	}
}

// List-only unions. A detail edit always uses the selected host's own fields.
func (resp *HostResponse) memberDetails(v *db.InventoryRead, h *db.Host) {
	if h.Device == nil {
		return
	}
	seen := make(map[string]bool)
	resp.Tags = nil
	resp.Identity.Software = nil
	for _, m := range h.Device.Members {
		for _, tag := range m.Tags {
			if !seen[tag] {
				resp.Tags = append(resp.Tags, tag)
				seen[tag] = true
			}
		}
		local := v.AddressIdentity(m.ID)
		resp.Identity.Software = append(resp.Identity.Software, local.Software...)
		resp.Ports = append(resp.Ports, m.Ports...)
	}
	if resp.Identity.Software == nil {
		resp.Identity.Software = []identity.SoftwareAnswer{}
	}
}

type deviceEditor interface {
	JoinHosts(context.Context, []uuid.UUID) error
	SeparateHost(context.Context, uuid.UUID, bool) error
}

func (h *HostHandler) WithDeviceEditor(editor deviceEditor) *HostHandler {
	h.devices = editor
	return h
}

type JoinHostsRequest struct {
	HostIDs []string `json:"host_ids" validate:"required" minItems:"2"`
}

type SeparateHostRequest struct {
	All bool `json:"all"`
}

type DeviceEditResult struct {
	HostID string `json:"host_id" validate:"required"`
}

// JoinHosts groups the selected hosts without changing their records.
//
// @Summary Join hosts into one device
// @Tags Hosts
// @Accept json
// @Produce json
// @Param body body JoinHostsRequest true "Host IDs"
// @Success 200 {object} DeviceEditResult
// @Failure 400,401,403,404,500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/join [post]
// @ID joinHosts
func (h *HostHandler) JoinHosts(w http.ResponseWriter, r *http.Request) {
	var req JoinHostsRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	const minimum = 2
	ids := make([]uuid.UUID, 0, len(req.HostIDs))
	seen := make(map[uuid.UUID]bool)
	for _, raw := range req.HostIDs {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || seen[id] {
			writeError(w, r, http.StatusBadRequest, errors.New("expected distinct host IDs"))
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) < minimum {
		writeError(w, r, http.StatusBadRequest, errors.New("select at least two hosts"))
		return
	}
	if err := h.devices.JoinHosts(r.Context(), ids); err != nil {
		handleDatabaseError(w, r, err, "join", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, DeviceEditResult{HostID: ids[0].String()})
}

// SeparateHost separates one or all addresses and remembers the choice.
//
// @Summary Separate addresses from a device
// @Tags Hosts
// @Accept json
// @Produce json
// @Param id path string true "Host UUID"
// @Param body body SeparateHostRequest true "Separate this address or all addresses"
// @Success 200 {object} DeviceEditResult
// @Failure 400,401,403,404,500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/separate [post]
// @ID separateHost
func (h *HostHandler) SeparateHost(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req SeparateHostRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.devices.SeparateHost(r.Context(), id, req.All); err != nil {
		handleDatabaseError(w, r, err, "separate", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, DeviceEditResult{HostID: id.String()})
}
