package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/db"
)

// HostOSRequest is the body of PUT /hosts/{id}/os. Send a firmware name or a family (with an
// optional name and version) to set a manual OS, which scans keep,
// "confirm": true with the detected OS to confirm it, which scans then keep too,
// or {"automatic": true} to hand the OS back to detection.
type HostOSRequest struct {
	// Family is a normalized OS family; known aliases such as "FreeBSD" or
	// "Mac OS X" are accepted and normalized.
	Family string `json:"family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
	// Name is the full OS name, e.g. "Apple tvOS".
	Name string `json:"name,omitempty" maxLength:"120"`
	// Version is the OS version, e.g. "17.4".
	Version string `json:"version,omitempty" maxLength:"100"`
	// Confirm marks the detected OS as confirmed by the user. Send the
	// family, name and version the user saw (os_family, os_name and
	// os_version_detail); a 409 means no single current detection matches. Not
	// with automatic or a reason.
	Confirm bool `json:"confirm,omitempty"`
	// Automatic clears a manual or confirmed OS and restores the eligible
	// detection, if any.
	Automatic bool `json:"automatic,omitempty"`
	// Reason says why the OS was chosen; it is kept with the manual OS and
	// returned as os_reason. Not with automatic.
	Reason string `json:"reason,omitempty" maxLength:"500"`
}

func validateOSName(name string) error {
	if utf8.RuneCountInString(name) > maxOSNameLength {
		return fmt.Errorf("OS name must be at most %d characters", maxOSNameLength)
	}
	return nil
}

// toManualOS validates the request and returns the manual OS it sets, or
// nil for confirm and automatic. The service checks and normalizes the family.
func (req *HostOSRequest) toManualOS() (*db.ManualOS, error) {
	family := strings.TrimSpace(req.Family)
	if req.Automatic {
		if family != "" || req.Name != "" || req.Version != "" || req.Reason != "" || req.Confirm {
			return nil, fmt.Errorf("automatic takes no family, name, version, reason or confirm")
		}
		return nil, nil
	}
	if family == "" && strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf(`a family or firmware name is required (or send {"automatic": true})`)
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateOSName(req.Name); err != nil {
		return nil, err
	}
	if req.Confirm {
		if req.Reason != "" {
			return nil, fmt.Errorf("confirm takes no reason")
		}
		return nil, nil
	}
	if utf8.RuneCountInString(req.Version) > maxOSVersionLength {
		return nil, fmt.Errorf("version too long (max %d characters)", maxOSVersionLength)
	}
	reason, err := validateOverrideReason(req.Reason)
	if err != nil {
		return nil, err
	}
	return &db.ManualOS{Family: family, Name: req.Name, Version: req.Version, Reason: reason}, nil
}

// SetHostOS handles PUT /api/v1/hosts/{id}/os.
//
//	@Summary	Set, confirm or clear a host's OS
//	@Description	Set an OS family or firmware and optional version. Scans keep a manual OS (they still record
//	@Description	nmap's match in os_details), and the device type classifier trusts it. Send
//	@Description	"confirm": true with the detected family, name and version to confirm them instead: scans
//	@Description	keep the OS, and os_source is "confirmed". Send {"automatic": true} to restore the
//	@Description	current eligible detection, if any. The device type is reclassified.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Param	body body HostOSRequest true "OS payload"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "Confirm: the host has no detected OS, or another one than sent"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{id}/os [put]
//	@ID	setHostOS
func (h *HostHandler) SetHostOS(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req HostOSRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	os, err := req.toManualOS()
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var host *db.Host
	if req.Confirm {
		seen := db.SeenOS{Family: req.Family, Name: req.Name, Version: req.Version}
		host, err = h.service.ConfirmOS(r.Context(), hostID, seen)
	} else {
		host, err = h.service.SetOS(r.Context(), hostID, os)
	}
	if err != nil {
		handleDatabaseError(w, r, err, "set OS of", entityTypeHost, h.logger)
		return
	}
	h.writeHost(w, r, http.StatusOK, host, false)
}

// BulkHostOSRequest is the body of POST /hosts/bulk/os.
type BulkHostOSRequest struct {
	// HostIDs lists the hosts to change, at most 500.
	HostIDs []string `json:"host_ids,omitempty" maxItems:"500"`
	// AllMatching acts on every host the GET /hosts filters in the query
	// string select, at most 500, instead of HostIDs. Without filters that
	// is every host (a 400 when there are more than 500).
	AllMatching bool `json:"all_matching,omitempty"`
	// Family, Name, Version and Automatic are as in PUT /hosts/{id}/os.
	Family    string `json:"family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
	Name      string `json:"name,omitempty" maxLength:"120"`
	Version   string `json:"version,omitempty" maxLength:"100"`
	Automatic bool   `json:"automatic,omitempty"`
	// Reason is as in PUT /hosts/{id}/os: kept with the manual OS of every
	// host, not allowed with automatic.
	Reason string `json:"reason,omitempty" maxLength:"500"`
}

// BulkHostOSResponse reports a bulk OS change.
type BulkHostOSResponse struct {
	// Updated counts the listed hosts that exist and were changed.
	Updated int `json:"updated"`
}

// BulkSetHostOS handles POST /api/v1/hosts/bulk/os.
//
//	@Summary	Set or clear the manual OS of several hosts
//	@Description	Sets the same manual OS on every listed host, or, with "automatic", restores their
//	@Description	detected OS. Their device types are reclassified. Unknown host IDs are skipped.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	body body BulkHostOSRequest true "Hosts and OS"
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
//	@Success	200 {object} BulkHostOSResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/bulk/os [post]
//	@ID	bulkSetHostOS
func (h *HostHandler) BulkSetHostOS(w http.ResponseWriter, r *http.Request) {
	var req BulkHostOSRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	ids, ok := h.resolveBulkHostIDs(w, r, req.HostIDs, req.AllMatching)
	if !ok {
		return
	}
	single := HostOSRequest{Family: req.Family, Name: req.Name, Version: req.Version, Automatic: req.Automatic,
		Reason: req.Reason}
	os, err := single.toManualOS()
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	db.EndInventory(r.Context())
	n, err := h.service.BulkSetOS(r.Context(), ids, os)
	if err != nil {
		handleDatabaseError(w, r, err, "set OS of", entityTypeHosts, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, BulkHostOSResponse{Updated: int(n)})
}
