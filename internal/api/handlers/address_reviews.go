package handlers

import (
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// AddressReviewsResponse counts distinct addresses and includes every current record for each.
type AddressReviewsResponse struct {
	Data       []db.AddressReview `json:"data"`
	Pagination PaginationInfo     `json:"pagination"`
}

// ListAddressReviews handles GET /api/v1/devices/reviews/address-prefixes.
//
//	@Summary	List IP addresses requiring prefix review
//	@Description	Discovery and MAC enrichment skip new reports for IPs stored with a shortened prefix.
//	@Description	Each item includes all current records for one IP, including any full-length match.
//	@Description	Records show the original address with prefix and optional device link. No owner is selected.
//	@Tags	Devices
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "IP addresses per page" default(50) maximum(100)
//	@Success	200 {object} AddressReviewsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/devices/reviews/address-prefixes [get]
//	@ID	listAddressReviews
func (h *DeviceHandler) ListAddressReviews(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	data, total, err := h.svc.ListAddressReviews(r.Context(), params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list", "address reviews", h.logger)
		return
	}
	if data == nil {
		data = make([]db.AddressReview, 0)
	}
	writePaginatedResponse(w, r, data, params, total)
}
