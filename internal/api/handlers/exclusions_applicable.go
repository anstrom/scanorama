package handlers

import (
	"fmt"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"net/http"
	"strings"

	"github.com/anstrom/scanorama/internal/services"
)

// ApplicableExclusionsResponse lists the address ranges a scan must skip.
type ApplicableExclusionsResponse struct {
	// Exclusions are the excluded ranges in CIDR notation.
	Exclusions []string `json:"exclusions" example:"10.0.5.7/32"`
}

// GetApplicableExclusions handles GET /api/v1/exclusions/applicable.
//
//	@Summary	List the exclusions that apply to scan targets
//	@Description	Get the enabled exclusions a scan of the given targets must skip: every global exclusion, and
//	@Description	the exclusions of each registered network that overlaps a target. With a hostname among the
//	@Description	targets every enabled exclusion is returned, since the name may resolve into any network.
//	@Description	A scanner on another machine (scanorama scan --local) asks this before it runs nmap.
//	@Tags	Exclusions
//	@Produce	json
//	@Param	targets query string true "Comma-separated scan targets: IP addresses, CIDR ranges or hostnames (at most 100)"
//	@Success	200 {object} ApplicableExclusionsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/exclusions/applicable [get]
//	@ID	listApplicableExclusions
func (h *NetworkHandler) GetApplicableExclusions(w http.ResponseWriter, r *http.Request) {
	targets, err := parseTargetsParam(r.URL.Query().Get("targets"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	excluded, err := h.service.ApplicableExclusions(r.Context(), targets)
	if err != nil {
		handleDatabaseError(w, r, err, "list", "applicable exclusions", h.logger)
		return
	}

	// Strings never returns nil, so an empty list encodes as [].
	writeJSON(w, r, http.StatusOK, ApplicableExclusionsResponse{Exclusions: excluded.Strings()})
}

// parseTargetsParam splits a comma-separated ?targets= value and checks that
// each one is a scan target.
func parseTargetsParam(raw string) ([]string, error) {
	var targets []string
	for _, target := range strings.Split(raw, ",") {
		if target = strings.TrimSpace(target); target != "" {
			targets = append(targets, target)
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("targets is required")
	}
	if len(targets) > services.MaxTargetCount {
		return nil, fmt.Errorf("too many targets (max %d)", services.MaxTargetCount)
	}
	for i, target := range targets {
		if err := nmapexec.RejectZoneID(target); err != nil {
			return nil, err
		}
		if len(target) > services.MaxTargetLength || !services.IsValidScanTarget(target) {
			return nil, fmt.Errorf("target %d is not a valid IP address, CIDR range, or hostname", i+1)
		}
	}
	return targets, nil
}
