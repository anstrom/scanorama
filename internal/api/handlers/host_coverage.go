package handlers

import (
	"net/http"
)

// HostCoverageResponse counts the hosts matching a filter and what is missing
// for them.
type HostCoverageResponse struct {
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
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown)
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	os query string false "Filter by OS family; known names are normalized (FreeBSD matches BSD); Unknown selects hosts with no OS family"
//	@Param	network query string false "Filter by IP address or CIDR range"
//	@Param	exclude_vacated query bool false "Leave out hosts whose last known address another host holds" default(false)
//	@Param	slow_scan_id query string false "Count slow hosts among the targets of a stored scan" format(uuid)
//	@Param	slow_targets query string false "Count slow hosts among these comma-separated IPs, CIDRs or inventory names"
//	@Param	vendor query string false "Filter by vendor, case-insensitive substring"
//	@Param	search query string false "Search IP address, hostname, PTR names and DNS zone names (records and CNAME aliases)"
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
		Total: c.Total,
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
