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
//	@Summary	Keep a conflicting MAC report separate from a host
//	@Description	keep_separate is the only action. It retains the candidate's evidence and leaves the
//	@Description	current host record, its MAC and device link unchanged. The candidate MAC does not become
//	@Description	a second active owner of the address.
//	@Description	Further reports of this MAC pair stay resolved while the host identity remains unchanged.
//	@Description	After reassignment a report starts a new comparison, even if the previous values return.
//	@Description	evidence_version must equal the candidate's evidence_version the reviewer saw. A candidate
//	@Description	without one is outdated and cannot be decided. A changed comparison returns 409.
//	@Description	Exact retries have no effect.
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
//	@Failure	409 {object} ErrorResponse "Candidate evidence changed, resolved or decided differently"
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
// still current is the repository's check.
func validateAddressDecision(d db.HostAddressDecision) error {
	if d.Action != identityActionKeepSeparate {
		return fmt.Errorf("action must be %q", identityActionKeepSeparate)
	}
	if !evidenceVersionPattern.MatchString(d.EvidenceVersion) {
		return errors.New("evidence_version must be 64 lowercase hexadecimal characters")
	}
	return nil
}
