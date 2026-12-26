package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/services"
)

// ContributionInput accepts only the target and a firsthand public identity.
type ContributionInput struct {
	HostID                  string `json:"host_id" jsonschema:"inventory host UUID" binding:"required"`
	Manufacturer            string `json:"manufacturer" jsonschema:"user-stated public maker" binding:"required"`
	Product                 string `json:"product" jsonschema:"user-stated public model" binding:"required"`
	ConfirmedPublicIdentity bool   `json:"confirmed_public_identity" binding:"required"`
}

type contributionReporter interface {
	Report(context.Context, services.ContributionRequest) (services.ContributionReport, error)
}

// PreviewContribution handles a read-only inventory preview.
//
// @Summary Preview a public product contribution without publishing
// @Description Requires firsthand confirmation. Any edits require a fresh preview.
// @Tags products
// @Accept json
// @Produce json
// @Param request body ContributionInput true "Confirmed public identity and target"
// @Success 200 {object} services.ContributionReport
// @Failure 400,401,403,413,500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /products/contributions/preview [post]
func PreviewContribution(service contributionReporter, authEnabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !authEnabled {
			writeError(w, r, http.StatusForbidden, errors.New("product previews require authentication to be enabled"))
			return
		}
		var input ContributionInput
		err := parseJSON(r, &input)
		if errors.Is(err, errRequestBodyTooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, err)
			return
		}
		if err != nil || !input.ConfirmedPublicIdentity ||
			strings.TrimSpace(input.Manufacturer) == "" || strings.TrimSpace(input.Product) == "" {
			writeError(w, r, http.StatusBadRequest,
				errors.New("provide only a host ID and firsthand confirmed public identity"))
			return
		}
		id, err := uuid.Parse(input.HostID)
		if err != nil || id == uuid.Nil {
			writeError(w, r, http.StatusBadRequest, errors.New("a valid host ID is required"))
			return
		}
		report, err := service.Report(r.Context(), services.ContributionRequest{
			Target: id, Manufacturer: input.Manufacturer, Product: input.Product,
			ConfirmedPublicIdentity: input.ConfirmedPublicIdentity,
		})
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, errors.New("product preview failed"))
			return
		}
		writeJSON(w, r, http.StatusOK, report)
	}
}
