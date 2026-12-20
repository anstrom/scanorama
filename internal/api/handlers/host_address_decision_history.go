package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// HostAddressDecisionsResponse lists stored address reviews made against a host.
type HostAddressDecisionsResponse struct {
	Data       []db.HostAddressDecisionRecord `json:"data"`
	Pagination PaginationInfo                 `json:"pagination"`
}

// GetHostAddressDecisions handles GET /api/v1/hosts/{id}/address-decisions.
//
//	@Summary	List address decisions for a host
//	@Description	Return reviews of address candidates made against this host ID, newest first.
//	@Description	Each record is the snapshot stored when the decision was made and never changes afterward.
//	@Description	incumbent_mac, candidate_mac and incumbent_device_id are omitted when the snapshot lacks them.
//	@Description	report is the observation the reviewer decided on. A retired host keeps its history.
//	@Description	replacement_host_id is the host a replace decision created, as recorded at that time. It is
//	@Description	omitted for other actions and does not imply that host still owns the address.
//	@Description	Actor IDs are not returned. This endpoint is read-only.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} HostAddressDecisionsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/address-decisions [get]
//	@ID	getHostAddressDecisions
func (h *HostHandler) GetHostAddressDecisions(w http.ResponseWriter, r *http.Request) {
	writeHostIdentityPage(h, w, r, h.service.GetHostAddressDecisions,
		"get address decisions for", "api_host_address_decisions_retrieved_total")
}
