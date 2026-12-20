package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
)

const (
	identityActionMerge         = "merge"
	identityActionKeepSeparate  = "keep_separate"
	maxIdentityDeviceNameLength = 255
)

// evidenceVersionPattern matches the SHA-256 hex digest a comparison reports.
var evidenceVersionPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// DecideHostIdentity handles POST /api/v1/hosts/{hostId}/identity-matches/{otherId}/decision.
//
//	@Summary	Decide whether two host addresses belong to one device
//	@Description	Merge links both addresses to one device and preserves both host records and their history.
//	@Description	Existing device links cannot be replaced. Two linked hosts can only be kept separate.
//	@Description	Keep separate hides the pair until it shares a new evidence type, MAC or SSH key.
//	@Description	evidence_version must equal the comparison the reviewer saw. A changed comparison returns 409.
//	@Description	device_name names the new device and is required only when neither host has a device.
//	@Description	Exact retries have no effect.
//	@Tags	Hosts
//	@Accept	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	otherId path string true "Other host ID" format(uuid)
//	@Param	body body db.HostIdentityDecision true "Decision"
//	@Success	204 "Decision recorded"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse "Host write access required"
//	@Failure	404 {object} ErrorResponse "Unknown host"
//	@Failure	409 {object} ErrorResponse "Evidence or device links changed, or pair decided differently"
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/identity-matches/{otherId}/decision [post]
//	@ID	decideHostIdentity
func (h *HostHandler) DecideHostIdentity(w http.ResponseWriter, r *http.Request) {
	hostID, otherID, err := identityPairFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var decision db.HostIdentityDecision
	if err := parseJSON(r, &decision); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := normalizeIdentityDecision(&decision); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	actor := middleware.DecisionActor(r.Context())
	if err := h.service.DecideHostIdentity(r.Context(), hostID, otherID, decision, actor); err != nil {
		handleDatabaseError(w, r, err, "decide identity for", entityTypeHost, h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	if h.metrics != nil {
		h.metrics.Counter("api_host_identity_decisions_total", map[string]string{"action": decision.Action})
	}
}

// identityPairFromPath reads two distinct host IDs from {id} and {otherId}.
func identityPairFromPath(r *http.Request) (hostID, otherID uuid.UUID, err error) {
	hostID, err = extractUUIDFromPath(r)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	raw := mux.Vars(r)["otherId"]
	otherID, err = uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("invalid otherId: %s", raw)
	}
	if hostID == otherID {
		return uuid.Nil, uuid.Nil, errors.New("a host cannot be compared with itself")
	}
	return hostID, otherID, nil
}

// normalizeIdentityDecision checks the request shape and trims device_name.
// Whether a name is required or allowed depends on stored links, which the
// repository checks.
func normalizeIdentityDecision(d *db.HostIdentityDecision) error {
	switch d.Action {
	case identityActionMerge, identityActionKeepSeparate:
	default:
		return fmt.Errorf("action must be %q or %q", identityActionMerge, identityActionKeepSeparate)
	}
	if !evidenceVersionPattern.MatchString(d.EvidenceVersion) {
		return errors.New("evidence_version must be 64 lowercase hexadecimal characters")
	}
	if d.DeviceName == "" {
		return nil
	}
	name := strings.TrimSpace(d.DeviceName)
	switch {
	case name == "":
		return errors.New("device_name must not be blank")
	case utf8.RuneCountInString(name) > maxIdentityDeviceNameLength:
		return fmt.Errorf("device_name too long (max %d characters)", maxIdentityDeviceNameLength)
	}
	d.DeviceName = name
	return nil
}
