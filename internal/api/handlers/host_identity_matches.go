package handlers

import (
	"context"
	"net/http"

	"github.com/google/uuid"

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
	writeHostIdentityPage(h, w, r, h.service.GetHostIdentityMatches,
		"get identity matches for", "api_host_identity_matches_retrieved_total")
}

// writeHostIdentityPage serves a page of identity data for the host in the path.
// Both named Swagger responses use an empty array for an empty page.
func writeHostIdentityPage[T any](
	h *HostHandler, w http.ResponseWriter, r *http.Request,
	get func(context.Context, uuid.UUID, int, int) ([]T, int64, error), operation, metric string,
) {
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

	data, total, err := get(r.Context(), hostID, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, operation, entityTypeHost, h.logger)
		return
	}
	if data == nil {
		data = make([]T, 0)
	}
	writePaginatedResponse(w, r, data, params, total)
	if h.metrics != nil {
		h.metrics.Counter(metric, nil)
	}
}
