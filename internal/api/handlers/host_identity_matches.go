package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityMatchesResponse lists other hosts sharing stored identity evidence.
type HostIdentityMatchesResponse struct {
	Data       []db.HostIdentityMatch `json:"data"`
	Pagination PaginationInfo         `json:"pagination"`
}

// GetHostIdentityMatches handles GET /api/v1/hosts/{id}/identity-matches.
//
//	@Summary	List hosts sharing identity evidence
//	@Description	Compare stored inventory records without changing device links.
//	@Description	Exclude same-device pairs and active Keep separate decisions in either direction.
//	@Description	Differences require values on both hosts with none in common. Missing evidence is ignored.
//	@Description	Names come from PTR and mDNS. SSH shows matching SHA256 or legacy MD5 fingerprints only.
//	@Description	Shared values alone do not establish that two addresses belong to one device.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} HostIdentityMatchesResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/identity-matches [get]
//	@ID	getHostIdentityMatches
func (h *HostHandler) GetHostIdentityMatches(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	data, total, err := h.service.GetHostIdentityMatches(r.Context(), hostID, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "get identity matches for", entityTypeHost, h.logger)
		return
	}
	if data == nil {
		data = make([]db.HostIdentityMatch, 0)
	}
	writeJSON(w, r, http.StatusOK, HostIdentityMatchesResponse{
		Data:       data,
		Pagination: newPaginationInfo(params, total),
	})
	if h.metrics != nil {
		h.metrics.Counter("api_host_identity_matches_retrieved_total", nil)
	}
}
