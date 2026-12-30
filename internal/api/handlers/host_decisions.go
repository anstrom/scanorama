package handlers

import (
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
)

// HostDecisionRequest names the affected live decisions, even when there are none.
type HostDecisionRequest struct {
	Action    identity.DecisionAction `json:"action" validate:"required" enums:"select,reject,unknown,revoke"`
	Kind      productcatalog.Kind     `json:"kind,omitempty" enums:"hardware,os,software"`
	Scope     identity.Scope          `json:"scope,omitempty"`
	ProductID string                  `json:"product_id,omitempty"`
	Label     string                  `json:"label,omitempty" maxLength:"120"`
	// Family may be omitted for catalog firmware.
	Family     string   `json:"family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
	Version    string   `json:"version,omitempty"`
	Edition    string   `json:"edition,omitempty"`
	Build      string   `json:"build,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Supersedes []string `json:"supersedes" validate:"required"`
}

// HostDecision is a history entry. A revocation has no target or state.
type HostDecision struct {
	ID         string                  `json:"id" validate:"required"`
	Action     identity.DecisionAction `json:"action" validate:"required" enums:"select,reject,unknown,revoke"`
	Kind       *productcatalog.Kind    `json:"kind" validate:"required" extensions:"x-nullable" enums:"hardware,os,software"` //nolint:lll // Swagger enum
	Scope      *identity.Scope         `json:"scope" validate:"required" extensions:"x-nullable"`
	ProductID  *string                 `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label      *string                 `json:"label" validate:"required" extensions:"x-nullable"`
	Family     *string                 `json:"family" validate:"required" extensions:"x-nullable"`
	Version    *string                 `json:"version" validate:"required" extensions:"x-nullable"`
	Edition    *string                 `json:"edition" validate:"required" extensions:"x-nullable"`
	Build      *string                 `json:"build" validate:"required" extensions:"x-nullable"`
	Reason     string                  `json:"reason" validate:"required"`
	DecidedAt  time.Time               `json:"decided_at" validate:"required"`
	Supersedes []string                `json:"supersedes" validate:"required"`
	State      *identity.DecisionState `json:"state" validate:"required" extensions:"x-nullable" enums:"live,inactive,superseded,revoked"` //nolint:lll // Swagger enum
}

// HostDecisionConflict gives the current set to review before retrying.
type HostDecisionConflict struct {
	ErrorResponse
	CurrentDecisionIDs []string `json:"current_decision_ids" validate:"required"`
}

// DecideHostIdentity records a decision and returns the updated host.
//
//	@Summary	Select or reject a product, answer unknown, or revoke decisions
//	@Description	Send supersedes even for the first decision ([]). OS selections require family and may include
//	@Description	version. Only software selections take edition and build.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	decision body HostDecisionRequest true "Decision and the live decisions it replaces"
//	@Success	200 {object} HostResponse{snmp_data=db.HostSNMPData{interfaces=[]db.SNMPInterface}}
//	@Failure	400,401,403,404,413,500,503 {object} ErrorResponse
//	@Failure	409 {object} HostDecisionConflict
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/identity/decisions [post]
//	@ID	decideHostIdentity
func (h *HostHandler) DecideHostIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := productHostID(w, r)
	if !ok {
		return
	}
	var body HostDecisionRequest
	if err := parseJSON(r, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if body.Kind == productcatalog.OS && body.Action == identity.ActionSelect {
		os := HostOSRequest{Family: body.Family, Name: body.Label, Version: body.Version, Reason: body.Reason}
		if os.Family == "" {
			os.Name = identity.FirmwareName(identity.Target{ProductID: body.ProductID, Label: body.Label})
			if os.Name == "" {
				writeError(w, r, http.StatusBadRequest, errors.New("family is required unless selecting firmware"))
				return
			}
		}
		manual, err := os.toManualOS()
		if err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		body.Reason = manual.Reason
	}
	if h.identities == nil {
		h.identityError(w, r, services.ErrHostRepositoryUnavailable)
		return
	}
	_, err := h.identities.Decide(r.Context(), id, identity.OperatorDecision{
		Action: body.Action, Kind: body.Kind, Scope: body.Scope, Reason: body.Reason,
		Target: identity.Target{ProductID: body.ProductID, Label: body.Label},
		Release: identity.Release{
			Family: body.Family, Version: body.Version, Edition: body.Edition, Build: body.Build,
		},
		Supersedes: body.Supersedes,
	})
	if err != nil {
		h.identityError(w, r, err)
		return
	}
	h.writeHostDetail(w, r, id)
}

// ListHostDecisions lists decisions newest first, including inactive and ended decisions.
//
//	@Summary	Read host identity decision history
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page, capped at 100" default(50)
//	@Success	200 {object} PaginatedResponse{data=[]HostDecision}
//	@Failure	400,401,404,500,503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/identity/decisions [get]
//	@ID	listHostDecisions
func (h *HostHandler) ListHostDecisions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := productHostID(w, r)
	if !ok {
		return
	}
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if params.Page-1 > math.MaxInt/params.PageSize {
		writeError(w, r, http.StatusBadRequest, errors.New("page offset too large"))
		return
	}
	if h.identities == nil {
		h.identityError(w, r, services.ErrHostRepositoryUnavailable)
		return
	}
	records, total, err := h.identities.History(r.Context(), id, time.Now(), params.Offset, params.PageSize)
	if err != nil {
		h.identityError(w, r, err)
		return
	}
	rows := make([]HostDecision, 0, len(records))
	for i := range records {
		rows = append(rows, decisionResponse(&records[i]))
	}
	writePaginatedResponse(w, r, rows, params, int64(total))
}

func decisionField[T comparable](v T) *T {
	var empty T
	if v == empty {
		return nil
	}
	return &v
}

func decisionResponse(d *services.DecisionRecord) HostDecision {
	return HostDecision{
		ID: d.ID, Action: d.Action, Kind: decisionField(d.Kind), Scope: decisionField(d.Scope),
		ProductID: decisionField(d.Target.ProductID), Label: decisionField(d.Label),
		Family: decisionField(d.Release.Family), Version: decisionField(d.Release.Version),
		Edition: decisionField(d.Release.Edition), Build: decisionField(d.Release.Build),
		Reason: d.Reason, DecidedAt: d.DecidedAt, Supersedes: append([]string{}, d.Supersedes...),
		State: decisionField(d.State),
	}
}
