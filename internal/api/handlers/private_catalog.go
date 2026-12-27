package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// PrivateCatalogServicer is the local catalog workflow used by the API.
type PrivateCatalogServicer interface {
	List() services.PrivateCatalogList
	Lookup(context.Context, uuid.UUID) (services.PrivateCatalogLookup, error)
	Preview(context.Context, string, services.PrivateCatalogRequest) (services.PrivateCatalogProposal, error)
	Confirm(context.Context, string, string) error
}

// PrivateCatalogHandler serves the authenticated private catalog routes.
type PrivateCatalogHandler struct {
	get         func() (PrivateCatalogServicer, error)
	authEnabled bool
	allowWrites bool
}

// NewPrivateCatalogHandler sets the authentication and write policies for the routes.
func NewPrivateCatalogHandler(
	get func() (PrivateCatalogServicer, error), authEnabled, allowWrites bool,
) *PrivateCatalogHandler {
	return &PrivateCatalogHandler{get: get, authEnabled: authEnabled, allowWrites: allowWrites}
}

func (h *PrivateCatalogHandler) access(
	w http.ResponseWriter, r *http.Request, write bool,
) (service PrivateCatalogServicer, callerID string) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authEnabled {
		writeError(w, r, http.StatusForbidden, errors.New("enable API authentication to use the private catalog"))
		return nil, ""
	}
	caller, role := privateCatalogCaller(r.Context())
	if caller == "" {
		writeError(w, r, http.StatusUnauthorized, errors.New("private catalog authentication required"))
		return nil, ""
	}
	if write && !h.allowWrites {
		writeError(w, r, http.StatusForbidden, errors.New("private catalog writes require api.allow_catalog_writes"))
		return nil, ""
	}
	if write && role != "" && role != auth.RoleAdmin {
		writeError(w, r, http.StatusForbidden, errors.New("private catalog writes require an administrator session"))
		return nil, ""
	}
	svc, err := h.get()
	if err != nil {
		slog.ErrorContext(r.Context(), "Open private catalog", "cause", products.CatalogFailureReason(err))
		writeError(w, r, http.StatusServiceUnavailable,
			errors.New("private catalog store unavailable; check server setup"))
		return nil, ""
	}
	return svc, caller
}

func privateCatalogCaller(ctx context.Context) (caller, role string) {
	session, _ := ctx.Value(middleware.SessionInfoKey).(*auth.SessionInfo)
	if session != nil && session.ID != "" {
		return "session:" + session.ID, session.Role
	}
	if key, ok := ctx.Value(middleware.APIKeyInfoKey).(*auth.APIKeyInfo); ok && key != nil && key.ID != "" {
		return "database-key:" + key.ID, ""
	}
	if id, ok := ctx.Value(middleware.ConfigKeyIDKey).(string); ok && id != "" {
		return "config-key:" + id, ""
	}
	return "", ""
}

// List lists local catalog rules and diagnostics.
//
//	@Summary	List private catalog rules
//	@Tags	Private Catalog
//	@Produce	json
//	@Success	200 {object} privateCatalogListResponse
//	@Failure	401,403,503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/private-catalog [get]
//	@ID	listPrivateCatalog
func (h *PrivateCatalogHandler) List(w http.ResponseWriter, r *http.Request) {
	if svc, _ := h.access(w, r, false); svc != nil {
		writeJSON(w, r, http.StatusOK, privateCatalogListFrom(svc.List()))
	}
}

// Lookup returns the effective product for one stored host.
//
//	@Summary	Look up a host's effective product
//	@Tags	Private Catalog
//	@Produce	json
//	@Param	id path string true "Host ID" format(uuid)
//	@Success	200 {object} privateCatalogLookupResponse
//	@Failure	400,401,403,404,500,503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/private-catalog/hosts/{id} [get]
//	@ID	lookupPrivateCatalogHost
func (h *PrivateCatalogHandler) Lookup(w http.ResponseWriter, r *http.Request) {
	svc, _ := h.access(w, r, false)
	if svc == nil {
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil || id == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid host ID is required"))
		return
	}
	result, err := svc.Lookup(r.Context(), id)
	if err != nil {
		writePrivateCatalogError(w, r, err)
		return
	}
	platformCandidates := result.PlatformCandidates
	if platformCandidates == nil {
		platformCandidates = make([]products.ProductRef, 0)
	}
	writeJSON(w, r, http.StatusOK, privateCatalogLookupResponse{
		Revision: result.Revision, Match: privateMatchFrom(result.Match),
		PlatformCandidates: platformCandidates, Manual: result.Manual,
	})
}

// Preview evaluates one proposed change using stored host evidence.
//
//	@Summary	Preview a private catalog change
//	@Tags	Private Catalog
//	@Accept	json
//	@Produce	json
//	@Param	request body privateCatalogPreviewRequest true "Proposed local change"
//	@Success	200 {object} privateCatalogPreviewResponse
//	@Failure	400,401,403,404,409,413,429,500,503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/private-catalog/preview [post]
//	@ID	previewPrivateCatalog
func (h *PrivateCatalogHandler) Preview(w http.ResponseWriter, r *http.Request) {
	svc, caller := h.access(w, r, false)
	if svc == nil {
		return
	}
	var body privateCatalogPreviewRequest
	if err := parseJSON(r, &body); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	if strings.TrimSpace(body.Revision) == "" || (body.TargetHost != nil && *body.TargetHost == uuid.Nil) {
		writeError(w, r, http.StatusBadRequest, errors.New("provide a revision and a valid target_host if supplied"))
		return
	}
	result, err := svc.Preview(r.Context(), caller, body.input())
	if err != nil {
		writePrivateCatalogError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, privateCatalogPreviewFrom(&result))
}

// Confirm persists the change bound to a live preview handle.
//
//	@Summary	Confirm a private catalog preview
//	@Description	Requires api.allow_catalog_writes and an administrator role for role-based sessions.
//	@Tags	Private Catalog
//	@Accept	json
//	@Produce	json
//	@Param	request body privateCatalogConfirmRequest true "Preview handle"
//	@Success	200 {object} privateCatalogConfirmResponse
//	@Failure	400,401,403,409,413,500,503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/private-catalog/confirm [post]
//	@ID	confirmPrivateCatalog
func (h *PrivateCatalogHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	svc, caller := h.access(w, r, true)
	if svc == nil {
		return
	}
	var body privateCatalogConfirmRequest
	if err := parseJSON(r, &body); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	if strings.TrimSpace(body.Handle) == "" {
		writeError(w, r, http.StatusBadRequest, errors.New("a preview handle is required"))
		return
	}
	if err := svc.Confirm(r.Context(), caller, body.Handle); err != nil {
		writePrivateCatalogError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, privateCatalogConfirmResponse{Revision: svc.List().Revision})
}

func writePrivateCatalogParseError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errRequestBodyTooLarge) {
		writeError(w, r, http.StatusRequestEntityTooLarge, requestBodyTooLarge(maxRequestBodySize(r)))
		return
	}
	writeError(w, r, http.StatusBadRequest, errors.New("provide one JSON object matching the request schema"))
}

func writePrivateCatalogError(w http.ResponseWriter, r *http.Request, err error) {
	status, message := http.StatusInternalServerError, "private catalog operation failed"
	switch {
	case errors.Is(err, products.ErrStaleRevision):
		status, message = http.StatusConflict, "catalog revision changed; list the rules and preview again"
	case errors.Is(err, services.ErrPrivatePreviewUnavailable):
		status, message = http.StatusConflict, "preview unavailable; request a new preview with this credential"
	case errors.Is(err, products.ErrNoPreviousRevision):
		status, message = http.StatusConflict, "no previous private catalog revision is available"
	case errors.Is(err, products.ErrInvalidPrivateRules):
		status, message = http.StatusBadRequest, "invalid rule set; check the private ID, YAML and override target"
		if reason := products.RuleConflictMessage(err); reason != "" {
			message = reason
		}
	case errors.Is(err, services.ErrInvalidPrivateCatalogAction):
		status, message = http.StatusBadRequest, "check the catalog action and its rule or rule_id arguments"
	case errors.Is(err, services.ErrPrivatePreviewLimit):
		status, message = http.StatusTooManyRequests, "too many pending previews; confirm one or retry after expiry"
	case apierrors.IsNotFound(err):
		status, message = http.StatusNotFound, "host not found"
	default:
		if clientCanceled(r.Context(), err) {
			w.WriteHeader(statusClientClosedRequest)
			return
		}
		slog.ErrorContext(r.Context(), "Private catalog operation failed", "cause", products.CatalogFailureReason(err))
	}
	writeError(w, r, status, errors.New(message))
}
