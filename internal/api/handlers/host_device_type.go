package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/services"
)

// DeviceTypeReclassifyStarter starts a background reclassification of every
// inferred or unclassified host matching the filters and returns how many
// hosts it queued. services.DeviceTypeReclassifier implements it.
type DeviceTypeReclassifyStarter interface {
	Start(ctx context.Context, filters *db.HostFilters) (int, error)
}

// WithDeviceTypeReclassifier sets what POST /hosts/device-type/reclassify
// starts; without it that endpoint answers 503.
func (h *HostHandler) WithDeviceTypeReclassifier(r DeviceTypeReclassifyStarter) *HostHandler {
	h.reclassifier = r
	return h
}

// maxBulkHostIDs caps how many hosts one bulk request may name.
const maxBulkHostIDs = 500

// deviceTypeAutomatic is the bulk device_type value that clears manual
// overrides and hands the hosts back to the classifier.
const deviceTypeAutomatic = "automatic"

// ReclassifyDeviceType handles POST /api/v1/hosts/{id}/device-type/reclassify.
//
//	@Summary	Reclassify a host's device type now
//	@Description	Re-run the device type classifier on the host's stored signals and save the inferred type,
//	@Description	confidence and evidence. A host whose type is set manually or confirmed is left alone (409):
//	@Description	set it to automatic first.
//	@Tags	Hosts
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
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
	h.writeHost(w, r, http.StatusOK, host, false)
}

// BulkDeviceTypeRequest is the body of POST /hosts/bulk/device-type.
type BulkDeviceTypeRequest struct {
	// HostIDs lists the hosts to change, at most 500.
	HostIDs []string `json:"host_ids,omitempty" maxItems:"500"`
	// AllMatching acts on every host the GET /hosts filters in the query
	// string select, at most 500, instead of HostIDs. Without filters that
	// is every host (a 400 when there are more than 500).
	AllMatching bool `json:"all_matching,omitempty"`
	// DeviceType is a device type, set as a manual override on every host,
	// or "automatic", which clears the overrides and reclassifies the hosts.
	DeviceType string `json:"device_type" enums:"automatic,router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown"` //nolint:lll // swagger enum list
	// Reason says why the type was chosen; it is kept with the manual type
	// on every host and returned as device_type_reason. Not with "automatic".
	Reason string `json:"reason,omitempty" maxLength:"500"`
}

// BulkDeviceTypeResponse reports a bulk device type change.
type BulkDeviceTypeResponse struct {
	// Updated counts the listed hosts that exist and were changed.
	Updated    int    `json:"updated"`
	DeviceType string `json:"device_type"`
}

// BulkSetDeviceType handles POST /api/v1/hosts/bulk/device-type.
//
//	@Summary	Set or clear the device type of several hosts
//	@Description	Sets the given device type as a manual override on every listed host, or, with
//	@Description	"automatic", clears their overrides and reclassifies them. Unknown host IDs are skipped.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	body body BulkDeviceTypeRequest true "Hosts and device type"
//	@Param	status query string false "With all_matching: filter by status" Enums(up,down,unknown,gone)
//	@Param	device_type query string false "With all_matching: filter by device type" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown)
//	@Param	pending_mac query bool false "With all_matching: select hosts with (true) or without (false) pending MAC conflicts"
//	@Param	ignore_scanning query bool false "With all_matching: select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "With all_matching: filter by device type source" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "With all_matching: inferred hosts at or below this confidence" minimum(0) maximum(100)
//	@Param	os query string false "With all_matching: filter by OS family"
//	@Param	product query string false "Filter by shown catalog product ID"
//	@Param	network query string false "With all_matching: filter by IP address or CIDR range"
//	@Param	vendor query string false "With all_matching: filter by vendor"
//	@Param	search query string false "With all_matching: search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	slow_scan_id query string false "With all_matching: select slow hosts among the targets of a stored scan" format(uuid)
//	@Param	slow_targets query string false "With all_matching: select slow hosts among these comma-separated IPs, CIDRs, or inventory names"
//	@Param	filter query string false "With all_matching: structured filter expression, JSON-encoded"
//	@Success	200 {object} BulkDeviceTypeResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/bulk/device-type [post]
//	@ID	bulkSetHostDeviceType
func (h *HostHandler) BulkSetDeviceType(w http.ResponseWriter, r *http.Request) {
	var req BulkDeviceTypeRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	ids, ok := h.resolveBulkHostIDs(w, r, req.HostIDs, req.AllMatching)
	if !ok {
		return
	}
	var typ *devicetype.Type
	switch {
	case req.DeviceType == deviceTypeAutomatic:
	case devicetype.Valid(req.DeviceType):
		t := devicetype.Type(req.DeviceType)
		typ = &t
	default:
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("unknown device_type %q (use a device type or %q)", req.DeviceType, deviceTypeAutomatic))
		return
	}

	reason, err := validateOverrideReason(req.Reason)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if typ == nil && reason != "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("reason needs a device_type; automatic takes none"))
		return
	}

	db.EndInventory(r.Context())
	n, err := h.service.BulkSetDeviceType(r.Context(), ids, typ, reason)
	if err != nil {
		handleDatabaseError(w, r, err, "set device type of", entityTypeHosts, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, BulkDeviceTypeResponse{Updated: int(n), DeviceType: req.DeviceType})
}

// resolveBulkHostIDs returns the hosts a bulk request acts on: the listed
// host_ids, or, with all_matching, every host the GET /hosts filters in the
// query string select. Either way at most maxBulkHostIDs. It writes a 400
// or 500 and returns false when the request is invalid or the lookup fails.
func (h *HostHandler) resolveBulkHostIDs(
	w http.ResponseWriter, r *http.Request, raw []string, allMatching bool,
) ([]uuid.UUID, bool) {
	if !allMatching {
		ids, err := parseBulkHostIDs(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return nil, false
		}
		return ids, true
	}
	if len(raw) > 0 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("send host_ids or all_matching, not both"))
		return nil, false
	}
	if err := validateBulkFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return nil, false
	}
	// One more than the cap tells "exactly 500" from "too many".
	ids, err := h.service.ListHostIDs(r.Context(), h.getHostFilters(r), maxBulkHostIDs+1)
	if err != nil {
		handleDatabaseError(w, r, err, "list", entityTypeHosts, h.logger)
		return nil, false
	}
	if len(ids) > maxBulkHostIDs {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf(
			"more than %d hosts match: narrow the filter", maxBulkHostIDs))
		return nil, false
	}
	return ids, true
}

// validateBulkFilterParams is validateHostFilterParams for a request that acts
// on every matching host. URL.Query leaves out a pair it cannot parse, which
// would widen the selection, so such a query is refused.
func validateBulkFilterParams(r *http.Request) error {
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		return fmt.Errorf("invalid query string: %w", err)
	}
	return validateHostFilterParams(r)
}

// parseBulkHostIDs checks a bulk request's host_ids: at least one, at most
// maxBulkHostIDs, each a UUID.
func parseBulkHostIDs(raw []string) ([]uuid.UUID, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("host_ids must not be empty")
	}
	if len(raw) > maxBulkHostIDs {
		return nil, fmt.Errorf("too many host_ids: maximum %d per request", maxBulkHostIDs)
	}
	ids := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("invalid host ID %q: %w", s, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ReclassifyAllResponse is the body of a 202 from
// POST /hosts/device-type/reclassify.
type ReclassifyAllResponse struct {
	// Queued counts the hosts the background run will reclassify.
	Queued int `json:"queued"`
}

// ReclassifyAllDeviceTypes handles POST /api/v1/hosts/device-type/reclassify.
//
//	@Summary	Reclassify the device type of every inferred host
//	@Description	Re-runs the device type classifier, in the background, for every host whose type is inferred or
//	@Description	not yet classified, optionally limited by the GET /hosts filters. Manual types are never touched.
//	@Description	Answers 202 with the number of hosts queued; a log line says when the run finishes. One run at a
//	@Description	time: a second request while one is in progress gets 409, and one during shutdown gets 503.
//	@Tags	Hosts
//	@Produce	json
//	@Param	status query string false "Filter by status" Enums(up,down,unknown,gone)
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown)
//	@Param	pending_mac query bool false "Select hosts with (true) or without (false) pending MAC conflicts"
//	@Param	ignore_scanning query bool false "Select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	os query string false "Filter by OS family"
//	@Param	product query string false "Filter by shown catalog product ID"
//	@Param	network query string false "Filter by IP address or CIDR range"
//	@Param	vendor query string false "Filter by vendor, case-insensitive substring"
//	@Param	search query string false "Search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	filter query string false "Structured filter expression, JSON-encoded"
//	@Success	202 {object} ReclassifyAllResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/device-type/reclassify [post]
//	@ID	reclassifyAllHostDeviceTypes
func (h *HostHandler) ReclassifyAllDeviceTypes(w http.ResponseWriter, r *http.Request) {
	if h.reclassifier == nil {
		writeError(w, r, http.StatusServiceUnavailable, fmt.Errorf("device type reclassification is not available"))
		return
	}
	if err := validateBulkFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	n, err := h.reclassifier.Start(r.Context(), h.getHostFilters(r))
	if stderrors.Is(err, services.ErrReclassifierStopped) {
		writeError(w, r, http.StatusServiceUnavailable, err)
		return
	}
	if err != nil {
		handleDatabaseError(w, r, err, "reclassify", entityTypeHosts, h.logger)
		return
	}
	h.logger.Info("Device type reclassification started", "hosts", n)
	writeJSON(w, r, http.StatusAccepted, ReclassifyAllResponse{Queued: n})
}
