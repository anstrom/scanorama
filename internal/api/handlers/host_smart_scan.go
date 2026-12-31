package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// SmartScanBatchQueuer queues a batch of smart scans.
type SmartScanBatchQueuer interface {
	QueueBatch(ctx context.Context, filter services.BatchFilter) (*services.BatchResult, error)
}

// WithSmartScanQueuer enables smart scans of the hosts a host filter selects.
func (h *HostHandler) WithSmartScanQueuer(q SmartScanBatchQueuer) *HostHandler {
	h.smartScan = q
	return h
}

// bulkSmartScanWriteTimeout is how long a bulk smart scan may take to answer.
const bulkSmartScanWriteTimeout = 2 * time.Minute

// triggerFilteredRequest names the hosts to smart scan.
type triggerFilteredRequest struct {
	// HostIDs lists the hosts, at most 500. Leave it out with all_matching.
	HostIDs []string `json:"host_ids,omitempty"`
	// AllMatching selects every host the query parameters match, at most 500.
	AllMatching bool `json:"all_matching,omitempty"`
	// Stage is run on every one of the hosts that is up and may be scanned;
	// device_identification only on those whose type is unknown or uncertain.
	// Empty runs for each host the stage it needs next, if any.
	Stage string `json:"stage,omitempty" enums:"os_detection,port_expansion,service_scan,identity_enrichment,device_identification,refresh"` //nolint:lll // swagger enum list
}

// TriggerFilteredSmartScan handles POST /api/v1/smart-scan/trigger-filtered.
//
//	@Summary	Smart scan selected or filtered hosts
//	@Description	Queues one smart scan for each listed host, or, with all_matching, for every host the
//	@Description	query parameters match. Never more than the hosts selected: none matching queues nothing.
//	@Description	Returns 400 when more than 500 hosts match.
//	@Tags	Smart Scan
//	@Accept	json
//	@Produce	json
//	@Param	body body triggerFilteredRequest true "Hosts and stage"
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
//	@Success	202 {object} services.BatchResult
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	413 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/smart-scan/trigger-filtered [post]
//	@ID	triggerSmartScanFiltered
func (h *HostHandler) TriggerFilteredSmartScan(w http.ResponseWriter, r *http.Request) {
	var req triggerFilteredRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if req.Stage != "" && !services.IsSelectableStage(req.Stage) {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("unknown stage %q", req.Stage))
		return
	}
	if req.AllMatching {
		if err := scanning.ValidateTargetFamilies(r.URL.Query().Get("network")); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}
	ids, ok := h.resolveBulkHostIDs(w, r, req.HostIDs, req.AllMatching)
	if !ok {
		return
	}
	// Queuing hundreds of hosts one by one may outlast the server's write
	// timeout. A writer that cannot extend its deadline (a test recorder) has
	// none to extend.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(bulkSmartScanWriteTimeout))
	result, err := h.smartScan.QueueBatch(r.Context(), services.BatchFilter{
		Stage: req.Stage, HostIDs: ids, Selected: true, Limit: len(ids),
	})
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to queue smart scan of filtered hosts")
		return
	}
	writeJSON(w, r, http.StatusAccepted, result)
}
