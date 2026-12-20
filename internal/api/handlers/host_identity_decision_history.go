package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityDecisionsResponse lists stored identity decisions involving a host.
type HostIdentityDecisionsResponse struct {
	Data       []db.HostIdentityDecisionRecord `json:"data"`
	Pagination PaginationInfo                  `json:"pagination"`
}

// GetHostIdentityDecisions handles GET /api/v1/hosts/{id}/identity-decisions.
//
//	@Summary	List identity decisions for a host
//	@Description	Return Merge and Keep separate decisions involving the host, newest first.
//	@Description	superseded_at marks decisions replaced by a later review of the same pair.
//	@Description	selected and other show the requested host and its peer immediately before the decision.
//	@Description	Differences are oriented to the selected host. Actor IDs are not returned.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} HostIdentityDecisionsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/identity-decisions [get]
//	@ID	getHostIdentityDecisions
func (h *HostHandler) GetHostIdentityDecisions(w http.ResponseWriter, r *http.Request) {
	writeHostIdentityPage(h, w, r, h.service.GetHostIdentityDecisions,
		"get identity decisions for", "api_host_identity_decisions_retrieved_total")
}
