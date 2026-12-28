package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/products"
)

// HostProductStore keeps what users say their hosts are.
// db.HostRepository implements it.
type HostProductStore interface {
	GetHostProductConfirmation(context.Context, uuid.UUID) (*db.HostProductConfirmation, error)
	SetHostProductConfirmation(
		context.Context, uuid.UUID, db.HostProductConfirmation,
	) (*db.HostProductConfirmation, error)
	ClearHostProductConfirmation(context.Context, uuid.UUID) error
}

// ProductsHandler exposes the catalog, host-scoped evidence and the user's
// own answer about a host's product.
type ProductsHandler struct {
	AuthEnabled bool
	Catalog     func() (*products.Catalog, error)
	// Diagnostics may be nil: the catalog then has no local rules.
	Diagnostics func() []products.Diagnostic
	Signals     func(context.Context, uuid.UUID) (products.Signals, error)
	// Confirmations may be nil: matches then carry no user answer and the
	// write endpoints answer 503.
	Confirmations HostProductStore
}

func (h *ProductsHandler) authorized(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if caller, _ := privateCatalogCaller(r.Context()); h.AuthEnabled && caller == "" {
		writeError(w, r, http.StatusUnauthorized, errors.New("catalog authentication required"))
		return false
	}
	return true
}

func (h *ProductsHandler) snapshot(w http.ResponseWriter, r *http.Request) *products.Catalog {
	if !h.authorized(w, r) {
		return nil
	}
	catalog, err := h.Catalog()
	if err != nil || catalog == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("product catalog unavailable"))
		return nil
	}
	return catalog
}

type productListResponse struct {
	products.Summary
	// Diagnostics lists rejected local rules and layers, and built-in entries
	// that a local rule replaces.
	Diagnostics []privateCatalogDiagnostic `json:"diagnostics" validate:"required"`
}

// List returns the active catalog for authenticated readers and built-ins in auth-disabled installations.
//
// @Summary List supported products, platforms and generic packs
// @Tags Products
// @Produce json
// @Success 200 {object} productListResponse
// @Failure 401,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /products [get]
// @ID listProducts
func (h *ProductsHandler) List(w http.ResponseWriter, r *http.Request) {
	if c := h.snapshot(w, r); c != nil {
		var diagnostics []products.Diagnostic
		if h.Diagnostics != nil {
			diagnostics = h.Diagnostics()
		}
		writeJSON(w, r, http.StatusOK, productListResponse{
			Summary: deviceChoices(c), Diagnostics: catalogDiagnosticsFrom(diagnostics),
		})
	}
}

// deviceChoices joins the picker to the same recognition targets as host reads.
// Private and administrator replacements own their own manual choices.
func deviceChoices(c *products.Catalog) products.Summary {
	summary := c.Summary()
	recognition, err := identity.DefaultDeviceRecognition()
	if err != nil {
		return summary
	}
	for i := range summary.Products {
		p := &summary.Products[i]
		if useDeviceHints(c, recognition, p.ID) {
			p.Models = recognition.HintModels(p.ID)
		}
	}
	return summary
}

func useDeviceHints(c *products.Catalog, r *identity.DeviceRecognition, id string) bool {
	if r.Vendor(id) == "" || c.Source(id) == products.SourcePrivate || c.Source(id) == products.SourceAdmin {
		return false
	}
	p, ok := c.FindProduct(id)
	return ok && r.Vendor(id) == p.Manufacturer
}

// Host evaluates stored observations without returning the observations themselves.
//
// @Summary Identify product and platform matches for a host
// @Description user_product holds what a user says the host is, when they have answered. The matches never use it.
// @Tags Products
// @Produce json
// @Param id path string true "Host UUID"
// @Success 200 {object} products.HostMatches
// @Failure 400,401,404,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/products [get]
// @ID hostProducts
func (h *ProductsHandler) Host(w http.ResponseWriter, r *http.Request) {
	c := h.snapshot(w, r)
	if c == nil {
		return
	}
	id, ok := productHostID(w, r)
	if !ok {
		return
	}
	signals, err := h.Signals(r.Context(), id)
	if err != nil {
		writeHostProductError(w, r, err, "host evidence unavailable")
		return
	}
	matches := c.MatchSummary(signals)
	if h.Confirmations != nil {
		confirmation, err := h.Confirmations.GetHostProductConfirmation(r.Context(), id)
		if err != nil {
			writeHostProductError(w, r, err, "host product answer unavailable")
			return
		}
		if confirmation != nil {
			matches.UserProduct = userProduct(c, confirmation)
		}
	}
	writeJSON(w, r, http.StatusOK, matches)
}

// HostProductRequest is the body of PUT /hosts/{id}/product.
type HostProductRequest struct {
	// Status is what the user answers: the host is this product, none of
	// the offered ones, or they do not know.
	Status string `json:"status" enums:"confirmed,none,unknown" validate:"required"`
	// ProductID is a product in the catalog. Required with "confirmed",
	// not allowed otherwise.
	ProductID string `json:"product_id,omitempty"`
	// Model is optional with "confirmed". An empty or omitted model clears the saved model.
	Model string `json:"model,omitempty" maxLength:"120"`
	// Reason is the user's own note about the answer.
	Reason string `json:"reason,omitempty" maxLength:"500"`
}

const maxHostProductModelLength = 120

// SetHostProduct saves what a user says a host is. It is an annotation:
// automatic matches, device type and public contributions do not change.
//
// @Summary Record what a user says a host's product is
// @Description Saves a user-supplied answer. Automatic product matches, device type and public contributions
// @Description are not affected.
// @Tags Products
// @Accept json
// @Produce json
// @Param id path string true "Host UUID"
// @Param body body HostProductRequest true "The user's answer"
// @Success 200 {object} products.UserProduct
// @Failure 400,401,403,404,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/product [put]
// @ID setHostProduct
func (h *ProductsHandler) SetHostProduct(w http.ResponseWriter, r *http.Request) {
	c := h.snapshot(w, r)
	if c == nil {
		return
	}
	id, ok := productHostID(w, r)
	if !ok || !h.canStore(w, r) {
		return
	}
	answer, err := parseHostProduct(r, c)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	saved, err := h.Confirmations.SetHostProductConfirmation(r.Context(), id, answer)
	if err != nil {
		writeHostProductError(w, r, err, "host product answer was not saved")
		return
	}
	writeJSON(w, r, http.StatusOK, userProduct(c, saved))
}

// ClearHostProduct removes the user's answer. It does not need the catalog,
// so an answer can be cleared while the catalog is unavailable.
//
// @Summary Clear what a user said a host's product is
// @Tags Products
// @Param id path string true "Host UUID"
// @Success 204 "Cleared, or there was no answer"
// @Failure 400,401,403,404,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/product [delete]
// @ID clearHostProduct
func (h *ProductsHandler) ClearHostProduct(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(w, r) {
		return
	}
	id, ok := productHostID(w, r)
	if !ok || !h.canStore(w, r) {
		return
	}
	if err := h.Confirmations.ClearHostProductConfirmation(r.Context(), id); err != nil {
		writeHostProductError(w, r, err, "host product answer was not cleared")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *ProductsHandler) canStore(w http.ResponseWriter, r *http.Request) bool {
	if h.Confirmations == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("host repository unavailable"))
		return false
	}
	return true
}

func productHostID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil || id == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid host ID is required"))
		return uuid.Nil, false
	}
	return id, true
}

// parseHostProduct reads and validates the body of a product answer.
func parseHostProduct(r *http.Request, c *products.Catalog) (db.HostProductConfirmation, error) {
	var req HostProductRequest
	var answer db.HostProductConfirmation
	if err := parseJSON(r, &req); err != nil {
		return answer, err
	}
	if strings.ContainsFunc(req.Model, unicode.IsControl) {
		return answer, errors.New("model must not contain control characters")
	}
	model := strings.TrimSpace(req.Model)
	if utf8.RuneCountInString(model) > maxHostProductModelLength {
		return answer, fmt.Errorf("model must be at most %d characters", maxHostProductModelLength)
	}
	switch req.Status {
	case db.ProductConfirmed:
		if _, ok := c.FindProduct(req.ProductID); !ok {
			return answer, errors.New("product_id must name a product in the catalog")
		}
	case db.ProductNone, db.ProductUnknown:
		if req.ProductID != "" {
			return answer, errors.New(`product_id is only allowed with status "confirmed"`)
		}
		if model != "" {
			return answer, errors.New(`model is only allowed with status "confirmed"`)
		}
	default:
		return answer, errors.New(`status must be "confirmed", "none" or "unknown"`)
	}
	reason, err := validateOverrideReason(req.Reason)
	if err != nil {
		return answer, err
	}
	return db.HostProductConfirmation{Status: req.Status, ProductID: req.ProductID, Model: model, Reason: reason}, nil
}

// userProduct renders a stored answer, naming the product from the catalog.
func userProduct(c *products.Catalog, stored *db.HostProductConfirmation) *products.UserProduct {
	out := &products.UserProduct{
		Status: stored.Status, ProductID: stored.ProductID, Model: stored.Model, Reason: stored.Reason,
	}
	if !stored.ConfirmedAt.IsZero() {
		at := stored.ConfirmedAt.UTC()
		out.ConfirmedAt = &at
	}
	if product, ok := c.FindProduct(stored.ProductID); ok {
		out.ProductName, out.Manufacturer = product.Name, product.Manufacturer
	}
	return out
}

// writeHostProductError answers 404 for a missing host and otherwise 500 with
// message, keeping the cause in the log.
func writeHostProductError(w http.ResponseWriter, r *http.Request, err error, message string) {
	if apierrors.IsNotFound(err) {
		writeError(w, r, http.StatusNotFound, errors.New("host not found"))
		return
	}
	handleInternalError(w, r, slog.Default(), err, message)
}
