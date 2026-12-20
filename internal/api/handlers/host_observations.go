package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// HostObservationsResponse includes summaries over the full history, even on an empty page.
type HostObservationsResponse struct {
	Data              []db.HostObservation `json:"data"`
	Pagination        PaginationInfo       `json:"pagination"`
	FirstDiscoveredBy *db.HostObservation  `json:"first_discovered_by" extensions:"x-nullable"`
	LastObservedBy    *db.HostObservation  `json:"last_observed_by" extensions:"x-nullable"`
	LastEnrichedBy    *db.HostObservation  `json:"last_enriched_by" extensions:"x-nullable"`
}

// GetHostObservations handles GET /api/v1/hosts/{id}/observations.
//
//	@Summary	List host observations
//	@Description	List sightings newest first. The full-history summaries are null when unknown.
//	@Description	last_enriched_by is the latest accepted enrichment by observation time, independent
//	@Description	of later scans or discovery. Reports held for review are excluded until accepted.
//	@Description	Reviewed merges retain the reported MAC on each accepted observation.
//	@Description	observed_mac is null when unrecorded. Later host edits never change it.
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} HostObservationsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/observations [get]
//	@ID	getHostObservations
func (h *HostHandler) GetHostObservations(w http.ResponseWriter, r *http.Request) {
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

	history, err := h.service.GetHostObservations(r.Context(), hostID, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "get observations for", entityTypeHost, h.logger)
		return
	}

	data := history.Data
	if data == nil {
		data = make([]db.HostObservation, 0)
	}
	writeJSON(w, r, http.StatusOK, HostObservationsResponse{
		Data:              data,
		Pagination:        newPaginationInfo(params, history.Total),
		FirstDiscoveredBy: history.FirstDiscoveredBy,
		LastObservedBy:    history.LastObservedBy,
		LastEnrichedBy:    history.LastEnrichedBy,
	})
	if h.metrics != nil {
		h.metrics.Counter("api_host_observations_retrieved_total", nil)
	}
}
