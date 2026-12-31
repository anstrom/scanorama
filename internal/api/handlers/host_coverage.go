package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// HostCoverageResponse counts the hosts matching a filter and what is missing
// for them.
type HostCoverageResponse struct {
	// OSGeneral is the denominator for OS coverage.
	OSGeneral      int `json:"os_general"`
	OSUndetermined int `json:"os_undetermined"`
	// Total is the number of matching hosts.
	Total int `json:"total"`
	// Missing counts the matching hosts that lack each kind of data. The filter
	// {"field":"missing","cmp":"is","value":"<key>"} lists the hosts of a count.
	Missing HostMissingCounts `json:"missing"`
	// NotPortScanned7d counts the matching hosts not port-scanned in the last
	// 7 days, including those never scanned. The filter
	// {"field":"port_scan_age_days","cmp":"gt","value":"7"} lists them.
	NotPortScanned7d int `json:"not_port_scanned_7d"`
	// WithOpenPorts counts the matching hosts with an open port, the ones
	// missing.services is counted among.
	WithOpenPorts int `json:"with_open_ports"`
	// KnowledgeScore counts the matching hosts in each score band; the upper
	// bound belongs to the next band, except 100.
	KnowledgeScore KnowledgeScoreDistribution `json:"knowledge_score"`
	// AvgKnowledgeScore is 0 when no host matches.
	AvgKnowledgeScore float64 `json:"avg_knowledge_score"`
}

// HostMissingCounts holds the number of hosts lacking each kind of data.
type HostMissingCounts struct {
	// Name counts hosts shown by their address because no usable name is known.
	Name int `json:"name"`
	OS   int `json:"os"`
	// DeviceType counts hosts that are unclassified or of type unknown.
	DeviceType int `json:"device_type"`
	MAC        int `json:"mac"`
	// Ports counts hosts that were never port-scanned.
	Ports int `json:"ports"`
	// Services counts hosts with an open port whose service is not identified.
	Services int `json:"services"`
}

// GetHostCoverage handles GET /api/v1/hosts/coverage.
//
//	@Summary	Get host coverage
//	@Description	Counts all hosts matching the filters, how many of them lack a name, OS, device type,
//	@Description	MAC address, port scan or identified service, and how many fall in each knowledge score
//	@Description	band. Takes the filters of GET /hosts.
//	@Tags	Hosts
//	@Produce	json
//	@Param	status query string false "Filter by status" Enums(up,down,unknown,gone)
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown)
//	@Param	pending_mac query bool false "Select hosts with (true) or without (false) pending MAC conflicts"
//	@Param	ignore_scanning query bool false "Select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	os query string false "Filter by OS family or platform. Unknown selects general hosts missing an OS"
//	@Param	product query string false "Filter by shown catalog product ID"
//	@Param	network query string false "Filter by IP address or CIDR range"
//	@Param	exclude_vacated query bool false "Leave out hosts whose last known address another host holds" default(false)
//	@Param	slow_scan_id query string false "Count slow hosts among the targets of a stored scan" format(uuid)
//	@Param	slow_targets query string false "Count slow hosts among these comma-separated IPs, CIDRs or inventory names"
//	@Param	vendor query string false "Filter by vendor, case-insensitive substring"
//	@Param	search query string false "Search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	filter query string false "Structured filter expression, JSON-encoded"
//	@Success	200 {object} HostCoverageResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/coverage [get]
//	@ID	getHostCoverage
func (h *HostHandler) GetHostCoverage(w http.ResponseWriter, r *http.Request) {
	if err := validateHostFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	c, err := h.service.HostCoverage(r.Context(), h.getHostFilters(r))
	if err != nil {
		handleDatabaseError(w, r, err, "count coverage of", entityTypeHosts, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, HostCoverageResponse{
		Total: c.Total, OSGeneral: c.OSGeneral, OSUndetermined: c.OSUndetermined,
		Missing: HostMissingCounts{
			Name: c.MissingName, OS: c.MissingOS, DeviceType: c.MissingDeviceType, MAC: c.MissingMAC,
			Ports: c.MissingPorts, Services: c.MissingServices,
		},
		NotPortScanned7d: c.NotPortScannedRecently,
		WithOpenPorts:    c.WithOpenPorts,
		KnowledgeScore: KnowledgeScoreDistribution{
			Band0to25: c.Score.Band0to25, Band25to50: c.Score.Band25to50,
			Band50to75: c.Score.Band50to75, Band75to100: c.Score.Band75to100,
		},
		AvgKnowledgeScore: c.Score.Average,
	})
}

// maxCoverageDetailHosts is the largest page the host list shows.
const maxCoverageDetailHosts = 100

// HostCoverageDetailsResponse holds what the coverage view shows of hosts
// beyond the host list.
type HostCoverageDetailsResponse struct {
	// Hosts has one entry for each requested host that exists, in no
	// particular order.
	Hosts []HostCoverageDetail `json:"hosts"`
}

// HostCoverageDetail is one host's ports and certificates.
type HostCoverageDetail struct {
	HostID string `json:"host_id"`
	// OpenPorts counts the ports whose latest state is open.
	OpenPorts int `json:"open_ports"`
	// IdentifiedPorts counts open ports whose service was identified by version
	// detection, a banner or SNMP.
	IdentifiedPorts int `json:"identified_ports"`
	// GuessedPorts counts open ports that only have a name from a port table.
	GuessedPorts int `json:"guessed_ports"`
	Certificates int `json:"certificates"`
}

// parseCoverageDetailIDs reads the comma-separated ids parameter.
func parseCoverageDetailIDs(raw string) ([]uuid.UUID, error) {
	if raw == "" {
		return nil, fmt.Errorf("ids is required: comma-separated host IDs")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > maxCoverageDetailHosts {
		return nil, fmt.Errorf("too many ids: maximum %d per request", maxCoverageDetailHosts)
	}
	ids := make([]uuid.UUID, len(parts))
	for i, part := range parts {
		id, err := uuid.Parse(part)
		if err != nil {
			return nil, fmt.Errorf("invalid host ID %q: %w", part, err)
		}
		ids[i] = id
	}
	return ids, nil
}

// GetHostCoverageDetails handles GET /api/v1/hosts/coverage/details.
//
//	@Summary	Get the coverage details of hosts
//	@Description	Returns how many open ports each host has, how many of them have an identified or only a
//	@Description	guessed service, and how many certificates are stored for it.
//	@Tags	Hosts
//	@Produce	json
//	@Param	ids query string true "Comma-separated host UUIDs, at most 100"
//	@Success	200 {object} HostCoverageDetailsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/coverage/details [get]
//	@ID	getHostCoverageDetails
func (h *HostHandler) GetHostCoverageDetails(w http.ResponseWriter, r *http.Request) {
	ids, err := parseCoverageDetailIDs(r.URL.Query().Get("ids"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	details, err := h.service.HostCoverageDetails(r.Context(), ids)
	if err != nil {
		handleDatabaseError(w, r, err, "read coverage of", entityTypeHosts, h.logger)
		return
	}
	resp := HostCoverageDetailsResponse{Hosts: make([]HostCoverageDetail, len(details))}
	for i, d := range details {
		resp.Hosts[i] = HostCoverageDetail{
			HostID: d.HostID.String(), OpenPorts: d.OpenPorts, IdentifiedPorts: d.IdentifiedPorts,
			GuessedPorts: d.GuessedPorts, Certificates: d.Certificates,
		}
	}
	writeJSON(w, r, http.StatusOK, resp)
}
