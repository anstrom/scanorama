package handlers

import (
	"context"
	stderrors "errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// ResolveMACConflictRequest is the request body for
// POST /api/v1/hosts/{id}/mac-conflicts/{mac}/resolve.
type ResolveMACConflictRequest struct {
	Action string `json:"action" enums:"same_host,new_host"`
}

// MergeHostRequest is the request body for POST /api/v1/hosts/{id}/merge.
type MergeHostRequest struct {
	SourceHostID string `json:"source_host_id"`
}

// GetHostIPHistory handles GET /api/v1/hosts/{id}/ip-history.
//
//	@Summary		Get host IP history
//	@Description	Return current and historical IP addresses observed for a host
//	@Tags			Hosts
//	@Produce		json
//	@Param			id	path		string	true	"Host UUID"
//	@Success		200	{array}		db.HostIPHistoryEntry
//	@Failure		400	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Router			/hosts/{id}/ip-history [get]
func (h *HostHandler) GetHostIPHistory(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	entries, err := h.service.GetHostIPHistory(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get host IP history", entityTypeHost, h.logger)
		return
	}
	if entries == nil {
		entries = make([]db.HostIPHistoryEntry, 0)
	}
	writeJSON(w, r, http.StatusOK, entries)
}

// GetHostMACConflicts handles GET /api/v1/hosts/{id}/mac-conflicts.
//
//	@Summary		List host MAC conflicts
//	@Description	Return unresolved conflicting MAC reports recorded at this host's IP
//	@Tags			Hosts
//	@Produce		json
//	@Param			id	path		string	true	"Host UUID"
//	@Success		200	{array}		db.HostMACConflict
//	@Failure		400	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Router			/hosts/{id}/mac-conflicts [get]
func (h *HostHandler) GetHostMACConflicts(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	conflicts, err := h.service.GetHostMACConflicts(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get host MAC conflicts", entityTypeHost, h.logger)
		return
	}
	if conflicts == nil {
		conflicts = make([]db.HostMACConflict, 0)
	}
	writeJSON(w, r, http.StatusOK, conflicts)
}

// ResolveHostMACConflict handles POST /api/v1/hosts/{id}/mac-conflicts/{mac}/resolve.
//
//	@Summary		Resolve a host MAC conflict
//	@Description	Resolve a conflicting MAC as either the same host (update MAC) or a new host at this IP
//	@Tags			Hosts
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string						true	"Host UUID"
//	@Param			mac		path		string						true	"Conflicting MAC address"
//	@Param			body	body		ResolveMACConflictRequest	true	"Resolution action"
//	@Success		200		{object}	db.ResolveMACConflictResult
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Router			/hosts/{id}/mac-conflicts/{mac}/resolve [post]
func (h *HostHandler) ResolveHostMACConflict(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	mac := mux.Vars(r)["mac"]
	if mac == "" {
		writeError(w, r, http.StatusBadRequest, errors.NewScanError(errors.CodeValidation, "MAC address is required"))
		return
	}

	var req ResolveMACConflictRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	res, err := h.service.ResolveHostMACConflict(r.Context(), id, mac, req.Action)
	if err != nil {
		if errors.IsCode(err, errors.CodeNotFound) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleDatabaseError(w, r, err, "resolve host MAC conflict", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, res)
}

// nameDuplicates sets the display name of each possible duplicate.
func (h *HostHandler) nameDuplicates(ctx context.Context, matches []db.HostDuplicateMatch) error {
	named := make([]services.NamedHost, len(matches))
	for i := range matches {
		m := &matches[i]
		named[i] = services.NamedHost{ID: m.HostID, IPAddress: m.IPAddress, Name: &m.HostName}
	}
	return h.names.SetNames(ctx, named)
}

// GetHostDuplicates handles GET /api/v1/hosts/{id}/duplicates.
//
//	@Summary		List possible duplicate hosts
//	@Description	Return other hosts sharing strong identity signals (MAC, mDNS/PTR, SSH key, TLS certificate).
//	@Description	display_name is the host's name as in the host list, hostname its stored hostname.
//	@Tags			Hosts
//	@Produce		json
//	@Param			id	path		string	true	"Host UUID"
//	@Success		200	{array}		db.HostDuplicateMatch
//	@Failure		400	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Router			/hosts/{id}/duplicates [get]
func (h *HostHandler) GetHostDuplicates(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	matches, err := h.service.GetHostDuplicates(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get host duplicates", entityTypeHost, h.logger)
		return
	}
	if matches == nil {
		matches = make([]db.HostDuplicateMatch, 0)
	}
	if err := h.nameDuplicates(r.Context(), matches); err != nil {
		handleDatabaseError(w, r, err, "name host duplicates", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, matches)
}

// HostPreviewUnavailable allows confirmation only for a time-limited or busy preview.
type HostPreviewUnavailable struct {
	ErrorResponse
	CanConfirm bool `json:"can_confirm,omitempty"`
}

func writePreviewUnavailable(w http.ResponseWriter, r *http.Request, message string) {
	writeJSON(w, r, http.StatusServiceUnavailable, HostPreviewUnavailable{
		ErrorResponse: ErrorResponse{
			Error: http.StatusText(http.StatusServiceUnavailable), Message: message,
			Timestamp: time.Now().UTC(), RequestID: getRequestIDFromContext(r.Context()),
		},
		CanConfirm: true,
	})
}

// PreviewHostDecision compares a host with a duplicate or pending MAC report.
//
//	@Summary		Preview a host merge or MAC conflict resolution
//	@Description	Show both inputs and the resulting records without saving changes.
//	@Tags			Hosts
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string	true	"Host UUID"
//	@Param			body	body		db.HostDecision	true	"Merge with source_host_id or resolve a reported mac"
//	@Success		200		{object}	db.HostDecisionPreview
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Failure		503		{object}	HostPreviewUnavailable
//	@Router			/hosts/{id}/identity-preview [post]
func (h *HostHandler) PreviewHostDecision(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req db.HostDecision
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := req.Validate(id); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if h.identities == nil {
		h.identityError(w, r, services.ErrHostRepositoryUnavailable)
		return
	}
	preview, err := h.identities.PreviewHostDecision(r.Context(), id, req)
	switch {
	case err == nil:
		writeJSON(w, r, http.StatusOK, preview)
	case stderrors.Is(err, db.ErrPreviewBusy):
		writePreviewUnavailable(w, r, "The host is being updated. Try again.")
	case stderrors.Is(err, db.ErrPreviewTimeout):
		writePreviewUnavailable(w, r, "The preview timed out. Try again.")
	case errors.IsConflict(err):
		writeError(w, r, http.StatusConflict, err)
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, err)
	default:
		h.identityError(w, r, err)
	}
}

// MergeHosts handles POST /api/v1/hosts/{id}/merge.
//
//	@Summary		Merge a duplicate host into this host
//	@Description	Merge source_host_id history, ports, banners, certs, groups, and tags into id and delete source
//	@Tags			Hosts
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string				true	"Target host UUID to keep"
//	@Param			body	body		MergeHostRequest	true	"Source host UUID to merge and delete"
//	@Success		200		{object}	db.MergeHostResult
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Router			/hosts/{id}/merge [post]
func (h *HostHandler) MergeHosts(w http.ResponseWriter, r *http.Request) {
	targetID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req MergeHostRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	sourceID, err := uuid.Parse(req.SourceHostID)
	if err != nil {
		writeError(w, r, http.StatusBadRequest,
			errors.NewScanError(errors.CodeValidation, "source_host_id must be a valid UUID"))
		return
	}

	res, err := h.service.MergeHosts(r.Context(), targetID, sourceID)
	if err != nil {
		handleDatabaseError(w, r, err, "merge hosts", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, res)
}

// DismissHostDuplicate handles POST /api/v1/hosts/{id}/duplicates/{otherId}/dismiss.
//
//	@Summary		Dismiss a duplicate host suggestion
//	@Description	Mark two hosts as distinct so they are no longer suggested as duplicates
//	@Tags			Hosts
//	@Produce		json
//	@Param			id		path	string	true	"Host UUID"
//	@Param			otherId	path	string	true	"Other host UUID"
//	@Success		204		"Dismissed"
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Router			/hosts/{id}/duplicates/{otherId}/dismiss [post]
func (h *HostHandler) DismissHostDuplicate(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	otherID, err := uuid.Parse(mux.Vars(r)["otherId"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest,
			errors.NewScanError(errors.CodeValidation, "otherId must be a valid UUID"))
		return
	}

	if err := h.service.DismissHostDuplicate(r.Context(), hostID, otherID); err != nil {
		handleDatabaseError(w, r, err, "dismiss host duplicate", entityTypeHost, h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
