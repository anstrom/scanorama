package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
)

type CatalogReader interface {
	SupportCatalog(context.Context, bool) (db.SupportCatalog, error)
	List() services.CatalogList
	Detail(string) (services.CatalogDetail, bool)
}

type LocalRuleServicer interface {
	List() services.LocalRuleList
	Lookup(context.Context, uuid.UUID) (services.LocalRuleLookup, error)
	Preview(context.Context, string, services.LocalRuleRequest) (services.LocalRuleProposal, error)
	ConfirmRevision(context.Context, string, string) (string, error)
}

type RuleContributionReporter interface {
	Report(context.Context, services.RuleContributionRequest) (services.RuleContributionReport, error)
}

// CatalogHandler keeps the publication path independent of the private store.
type CatalogHandler struct {
	AuthEnabled   bool
	AllowWrites   bool
	Counts        func(context.Context, db.SupportCatalog) (map[string]int, error)
	Catalog       func() (CatalogReader, error)
	Rules         func() (LocalRuleServicer, error)
	Contributions RuleContributionReporter
	Names         *services.HostNamer
}

func (h *CatalogHandler) reader(w http.ResponseWriter, r *http.Request) CatalogReader {
	w.Header().Set("Cache-Control", "no-store")
	if caller, _ := identityCaller(r.Context()); h.AuthEnabled && caller == "" {
		writeError(w, r, http.StatusUnauthorized, errors.New("catalog authentication required"))
		return nil
	}
	view, err := h.Catalog()
	if err != nil || view == nil {
		slog.ErrorContext(r.Context(), "Open product catalog", "cause", evidencerules.FailureReason(err))
		writeError(w, r, http.StatusServiceUnavailable, errors.New("product catalog unavailable"))
		return nil
	}
	return view
}

// ListProducts returns all choices in a single revision.
//
// @Summary List scoped products
// @Description With authentication disabled only bundled products are visible.
// @Description Diagnostics identify any unreadable local rules omitted from the catalog.
// @Tags Catalog
// @Produce json
// @Param If-None-Match header string false "ETag of a previous list"
// @Success 200 {object} services.CatalogList
// @Header 200 {string} ETag "Validator for this list"
// @Success 304 "Unchanged"
// @Failure 401,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /catalog/products [get]
// @ID listCatalogProducts
func (h *CatalogHandler) ListProducts(w http.ResponseWriter, r *http.Request) {
	view := h.reader(w, r)
	if view == nil {
		return
	}
	list := view.List()
	if list.Products == nil {
		list.Products = []services.CatalogProduct{}
	}
	// Model choices and lifecycle mappings can change independently of the
	// rule revision. Validate the representation, including those changes.
	body, err := json.Marshal(list)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, errResponseNotEncodable)
		return
	}
	tag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(body))
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	for _, line := range r.Header.Values("If-None-Match") {
		for token := range strings.SplitSeq(line, ",") {
			t := strings.TrimSpace(token)
			if t == "*" || t == tag || t == strings.TrimPrefix(tag, "W/") {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// ProductCounts keeps changing inventory data out of the cached product picker.
//
// @Summary Count hosts by shown product, omitting zero counts
// @Tags Catalog
// @Produce json
// @Success 200 {object} map[string]int
// @Failure 401,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /catalog/product-counts [get]
// @ID catalogProductCounts
func (h *CatalogHandler) ProductCounts(w http.ResponseWriter, r *http.Request) {
	view := h.reader(w, r)
	if view == nil {
		return
	}
	if h.Counts == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("inventory unavailable"))
		return
	}
	catalog, err := view.SupportCatalog(r.Context(), !h.AuthEnabled)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("product catalog unavailable"))
		return
	}
	counts, err := h.Counts(r.Context(), catalog)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("inventory unavailable"))
		return
	}
	visible := make(map[string]int)
	products := view.List().Products
	for i := range products {
		p := &products[i]
		if n := counts[p.ID]; n > 0 {
			visible[p.ID] = n
		}
	}
	writeJSON(w, r, http.StatusOK, visible)
}

var catalogID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Product returns a product and only its public rules.
//
// @Summary Get a scoped product and its bundled recognition rules
// @Description Diagnostics identify any unreadable local rules omitted from the catalog.
// @Tags Catalog
// @Produce json
// @Param id path string true "Canonical product ID"
// @Success 200 {object} services.CatalogDetail
// @Failure 400,401,404,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /catalog/products/{id} [get]
// @ID getCatalogProduct
func (h *CatalogHandler) Product(w http.ResponseWriter, r *http.Request) {
	view := h.reader(w, r)
	if view == nil {
		return
	}
	id := mux.Vars(r)["id"]
	if !catalogID.MatchString(id) {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid product ID is required"))
		return
	}
	detail, found := view.Detail(id)
	if !found {
		writeError(w, r, http.StatusNotFound, errors.New("product not found"))
		return
	}
	writeJSON(w, r, http.StatusOK, detail)
}

// canSave applies the same opt-in and role policy to the list and confirmation.
// Keys and sessions created from them carry no role.
func (h *CatalogHandler) canSave(ctx context.Context) bool {
	caller, role := identityCaller(ctx)
	return h.AuthEnabled && h.AllowWrites && caller != "" &&
		(role == "" || auth.RoleAllows(role, http.MethodPost, "/local-rules/confirm"))
}

func (h *CatalogHandler) caller(w http.ResponseWriter, r *http.Request, write bool) string {
	w.Header().Set("Cache-Control", "no-store")
	caller, _ := identityCaller(r.Context())
	switch {
	case !h.AuthEnabled:
		writeError(w, r, http.StatusForbidden, errors.New("enable API authentication for rule operations"))
	case caller == "":
		writeError(w, r, http.StatusUnauthorized, errors.New("rule operations require authentication"))
	case write && !h.canSave(r.Context()):
		writeError(w, r, http.StatusForbidden,
			errors.New("saving needs an administrator or an API key, and api.allow_catalog_writes must not be false"))
	default:
		return caller
	}
	return ""
}

func (h *CatalogHandler) local(
	w http.ResponseWriter, r *http.Request, write bool,
) (service LocalRuleServicer, id string) {
	caller := h.caller(w, r, write)
	if caller == "" {
		return nil, ""
	}
	svc, err := h.Rules()
	if err != nil || svc == nil {
		slog.ErrorContext(r.Context(), "Open local rules", "cause", evidencerules.FailureReason(err))
		writeError(w, r, http.StatusServiceUnavailable,
			errors.New("could not open local rules. Check the local rules directory and reload rules"))
		return nil, ""
	}
	return svc, caller
}

// ListRules reloads both layers and reports recovery information on failure.
//
// @Summary List private rules, diagnostics and available targets
// @Tags Local rules
// @Produce json
// @Success 200 {object} services.LocalRuleList
// @Failure 401,403,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /local-rules [get]
// @ID listLocalRules
func (h *CatalogHandler) ListRules(w http.ResponseWriter, r *http.Request) {
	if svc, _ := h.local(w, r, false); svc != nil {
		list := svc.List()
		list.CanSave = h.canSave(r.Context())
		writeJSON(w, r, http.StatusOK, list)
	}
}

// Lookup explains a stored host.
//
// @Summary Explain evidence rule matches for a host
// @Tags Local rules
// @Produce json
// @Param id path string true "Host ID" format(uuid)
// @Success 200 {object} services.LocalRuleLookup
// @Failure 400,401,403,404,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /local-rules/hosts/{id} [get]
// @ID lookupLocalRules
func (h *CatalogHandler) Lookup(w http.ResponseWriter, r *http.Request) {
	svc, _ := h.local(w, r, false)
	if svc == nil {
		return
	}
	id, ok := productHostID(w, r)
	if !ok {
		return
	}
	result, err := svc.Lookup(r.Context(), id)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, result)
}

type localRulePreviewRequest struct {
	Revision string `json:"revision" validate:"required"`
	Action   string `json:"action" validate:"required" enums:"upsert,disable,disable-all,enable,rollback"`

	Rule       *evidencerules.LocalRule `json:"rule,omitempty"`
	RuleID     string                   `json:"rule_id,omitempty"`
	TargetHost *uuid.UUID               `json:"target_host,omitempty" format:"uuid"`
}

// Preview creates an in-memory proposal.
//
// @Summary Preview a private rule change against stored evidence
// @Tags Local rules
// @Accept json
// @Produce json
// @Param request body localRulePreviewRequest true "Action against a listed revision"
// @Success 200 {object} services.LocalRuleProposal
// @Failure 400,401,403,404,409,413,429,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /local-rules/preview [post]
// @ID previewLocalRules
func (h *CatalogHandler) Preview(w http.ResponseWriter, r *http.Request) {
	svc, caller := h.local(w, r, false)
	if svc == nil {
		return
	}
	var body localRulePreviewRequest
	if err := parseJSON(r, &body); err != nil {
		var field *evidencerules.RuleValidation
		if errors.As(err, &field) {
			writeRuleError(w, r, fmt.Errorf("%w: %w", evidencerules.ErrInvalidRules, field))
		} else {
			writeIdentityParseError(w, r, err)
		}
		return
	}
	if strings.TrimSpace(body.Revision) == "" || body.Action == "" ||
		(body.TargetHost != nil && *body.TargetHost == uuid.Nil) {
		writeError(w, r, http.StatusBadRequest, errors.New("check the revision, action and optional target_host"))
		return
	}
	input := services.LocalRuleRequest{
		Revision: body.Revision, Action: services.LocalRuleAction(body.Action), Rule: body.Rule,
		RuleID: body.RuleID,
	}
	if body.TargetHost != nil {
		input.TargetHost = *body.TargetHost
	}
	result, err := svc.Preview(r.Context(), caller, input)
	if err == nil {
		err = h.nameHosts(r.Context(), result.Hosts)
	}
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, result)
}

func (h *CatalogHandler) nameHosts(ctx context.Context, hosts []services.LocalRuleHost) error {
	rows := make([]services.NamedHost, len(hosts))
	for i := range hosts {
		rows[i] = services.NamedHost{ID: hosts[i].HostID, IPAddress: hosts[i].IPAddress, Name: &hosts[i].HostName}
	}
	return h.Names.SetNames(ctx, rows)
}

type localRuleConfirmRequest struct {
	Handle string `json:"handle" validate:"required"`
}

type localRuleConfirmResponse struct {
	Revision string `json:"revision" validate:"required"`
}

// Confirm applies the current caller's preview once.
//
// @Summary Confirm a private rule preview
// @Description Role sessions need administrator access. Refused if api.allow_catalog_writes is false.
// @Tags Local rules
// @Accept json
// @Produce json
// @Param request body localRuleConfirmRequest true "Preview handle"
// @Success 200 {object} localRuleConfirmResponse
// @Failure 400,401,403,404,409,413,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /local-rules/confirm [post]
// @ID confirmLocalRules
func (h *CatalogHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	svc, caller := h.local(w, r, true)
	if svc == nil {
		return
	}
	var body localRuleConfirmRequest
	if err := parseJSON(r, &body); err != nil {
		writeIdentityParseError(w, r, err)
		return
	}
	if strings.TrimSpace(body.Handle) == "" {
		writeError(w, r, http.StatusBadRequest, errors.New("a preview handle is required"))
		return
	}
	revision, err := svc.ConfirmRevision(r.Context(), caller, body.Handle)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, localRuleConfirmResponse{Revision: revision})
}

// Contribution returns a local report. Only export is public.
//
// @Summary Preview a public rule contribution
// @Description If local_names needs confirmation, repeat with those exact acknowledged_names.
// @Tags Catalog
// @Accept json
// @Produce json
// @Param request body services.RuleContributionRequest true "Target and confirmed public identity"
// @Success 200 {object} services.RuleContributionReport
// @Failure 400,401,403,404,413,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /catalog/contributions/preview [post]
// @ID previewRuleContribution
func (h *CatalogHandler) Contribution(w http.ResponseWriter, r *http.Request) {
	if h.caller(w, r, false) == "" {
		return
	}
	var input services.RuleContributionRequest
	if err := parseJSON(r, &input); err != nil {
		writeIdentityParseError(w, r, err)
		return
	}
	validKind := input.Kind == productcatalog.Hardware || input.Kind == productcatalog.OS ||
		input.Kind == productcatalog.Software
	if input.Target == uuid.Nil || !validKind || !input.ConfirmedPublicIdentity ||
		strings.TrimSpace(input.Product) == "" || strings.TrimSpace(input.Vendor) == "" {
		writeError(w, r, http.StatusBadRequest, errors.New("provide target and confirmed kind, vendor and product"))
		return
	}
	if h.Contributions == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("inventory unavailable"))
		return
	}
	report, err := h.Contributions.Report(r.Context(), input)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, report)
}

func writeRuleError(w http.ResponseWriter, r *http.Request, err error) {
	status, message := http.StatusServiceUnavailable, "rule store or inventory unavailable"
	switch {
	case errors.Is(err, evidencerules.ErrStaleRevision), errors.Is(err, services.ErrLocalRuleImpactChanged),
		errors.Is(err, services.ErrLocalRulePreviewUnavailable):
		status, message = http.StatusConflict, "preview unavailable or changed; list the rules and preview again"
	case errors.Is(err, evidencerules.ErrNoPreviousRevision):
		status, message = http.StatusConflict, "no previous revision is available"
	case errors.Is(err, services.ErrLocalRulePreviewLimit):
		status, message = http.StatusTooManyRequests, "too many live previews; retry after expiry"
	case errors.Is(err, services.ErrInvalidLocalRuleAction):
		status, message = http.StatusBadRequest, "check the action and its rule or rule_id arguments"
	case errors.Is(err, evidencerules.ErrInvalidRules):
		status, message = http.StatusBadRequest, "invalid private rule set"
		if reason := evidencerules.RuleConflictMessage(err); reason != "" {
			message = reason
		} else if field, ok := errors.AsType[*evidencerules.RuleValidation](err); ok {
			message = field.Error()
		}
	case apierrors.IsNotFound(err):
		status, message = http.StatusNotFound, "host not found"
	case clientCanceled(r.Context(), err):
		w.WriteHeader(statusClientClosedRequest)
		return
	default:
		slog.ErrorContext(r.Context(), "Catalog operation failed", "cause", evidencerules.FailureReason(err))
	}
	response := errorResponse(r, status, errors.New(message))
	if status == http.StatusBadRequest {
		errors.As(err, &response.RuleError)
	}
	writeJSON(w, r, status, response)
}
