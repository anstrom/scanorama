package handlers

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
)

// DecideHostAddressCandidate handles POST /api/v1/hosts/{hostId}/address-candidates/{candidateId}/decision.
//
//	@Summary	Merge a conflicting MAC report into a host or keep it separate
//	@Description	merge applies the reviewed MAC and all held reports, with their original sources, to the
//	@Description	current host. Manual settings and the device link stay. A linked device also registers the
//	@Description	new MAC. Confirmed ownership of the address does not transfer. A nonempty vendor stays
//	@Description	unless it matches the lookup for the old MAC; an empty vendor takes the new MAC's lookup.
//	@Description	merge requires merge_available on the candidate. A MAC known for another device returns 409.
//	@Description	keep_separate retains the candidate's evidence and leaves the current host record, its MAC
//	@Description	and device link unchanged. The candidate MAC does not become a second active owner of the
//	@Description	address. Further reports of this MAC pair stay resolved while the host identity remains
//	@Description	unchanged. After reassignment a report starts a new comparison, even if the previous
//	@Description	values return.
//	@Description	evidence_version must equal the candidate's evidence_version the reviewer saw. A candidate
//	@Description	without one is outdated and cannot be decided. A changed comparison returns 409.
//	@Description	Exact retries have no effect. A different decision for a decided candidate returns 409.
//	@Tags	Hosts
//	@Accept	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	candidateId path string true "Address candidate ID" format(uuid)
//	@Param	body body db.HostAddressDecision true "Decision"
//	@Success	204 "Decision recorded"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse "Host write access required"
//	@Failure	404 {object} ErrorResponse "Unknown host"
//	@Failure	409 {object} ErrorResponse "Evidence changed, merge unavailable or decided differently"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/address-candidates/{candidateId}/decision [post]
//	@ID	decideHostAddressCandidate
func (h *HostHandler) DecideHostAddressCandidate(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	raw := mux.Vars(r)["candidateId"]
	candidateID, err := uuid.Parse(raw)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid candidateId: %s", raw))
		return
	}
	var decision db.HostAddressDecision
	if err := parseJSON(r, &decision); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := validateAddressDecision(decision); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	actor := middleware.DecisionActor(r.Context())
	if err := h.service.DecideHostAddressCandidate(r.Context(), hostID, candidateID, decision, actor); err != nil {
		handleDatabaseError(w, r, err, "decide address candidate for", entityTypeHost, h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	if h.metrics != nil {
		h.metrics.Counter("api_host_address_decisions_total", map[string]string{"action": decision.Action})
	}
}

// validateAddressDecision checks the request shape. Whether the evidence is
// still current and a merge is available are the repository's checks.
func validateAddressDecision(d db.HostAddressDecision) error {
	switch d.Action {
	case identityActionMerge, identityActionKeepSeparate:
	default:
		return fmt.Errorf("action must be %q or %q", identityActionMerge, identityActionKeepSeparate)
	}
	if !evidenceVersionPattern.MatchString(d.EvidenceVersion) {
		return errors.New("evidence_version must be 64 lowercase hexadecimal characters")
	}
	return nil
}
