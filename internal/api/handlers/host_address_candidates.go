package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// HostAddressCandidatesResponse lists pending MAC conflicts at a host's current address.
type HostAddressCandidatesResponse struct {
	Data       []db.HostAddressCandidate `json:"data"`
	Pagination PaginationInfo            `json:"pagination"`
}

// GetHostAddressCandidates handles GET /api/v1/hosts/{id}/address-candidates.
//
//	@Summary	List pending MAC conflicts at a host's address
//	@Description	Compare reported MACs with the MAC stored at the time of each conflict.
//	@Description	Candidates are review evidence held apart from the inventory and never change the host record.
//	@Description	first_report and latest_report are the earliest and latest held reports by observation time.
//	@Description	incumbent_first_report and incumbent_latest_report identify the earliest and latest accepted
//	@Description	sightings on this host record that explicitly reported the stored MAC at this IP.
//	@Description	Both are omitted if no such sighting exists or incumbent_changed is true.
//	@Description	Changes to either displayed sighting invalidate a pending confirmation.
//	@Description	incumbent_changed means the address, MAC or device assignment changed since the comparison.
//	@Description	Returning to the same values does not make an earlier comparison actionable again.
//	@Description	evidence_version identifies the comparison for a decision. It is omitted when the conflict is
//	@Description	outdated or its evidence is unavailable, and such a candidate cannot be decided.
//	@Description	merge_available says whether a merge decision can apply the candidate MAC to this host.
//	@Description	incumbent_vendor is the host's current vendor. merge_vendor is the vendor the host would have
//	@Description	after a merge. Either is omitted when unknown.
//	@Description	replace_available says whether a replace decision can retire this host and start a new one
//	@Description	for the candidate MAC. A MAC registered to any device or on a current device-linked host
//	@Description	is ineligible. replace_vendor is the vendor lookup for the candidate MAC, the vendor
//	@Description	the new host would have. It is omitted when unknown.
//	@Description	A retired host returns an empty list. This endpoint is read-only.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} HostAddressCandidatesResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/address-candidates [get]
//	@ID	getHostAddressCandidates
func (h *HostHandler) GetHostAddressCandidates(w http.ResponseWriter, r *http.Request) {
	writeHostIdentityPage(h, w, r, h.service.GetHostAddressCandidates,
		"get address candidates for", "api_host_address_candidates_retrieved_total")
}
