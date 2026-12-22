package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/products"
)

// ProductsHandler exposes a read-only catalog and host-scoped evidence.
type ProductsHandler struct {
	AuthEnabled bool
	Catalog     func() (*products.Catalog, error)
	Signals     func(context.Context, uuid.UUID) (products.Signals, error)
}

func (h *ProductsHandler) snapshot(w http.ResponseWriter, r *http.Request) *products.Catalog {
	w.Header().Set("Cache-Control", "no-store")
	if caller, _ := privateCatalogCaller(r.Context()); h.AuthEnabled && caller == "" {
		writeError(w, r, http.StatusUnauthorized, errors.New("catalog authentication required"))
		return nil
	}
	catalog, err := h.Catalog()
	if err != nil || catalog == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("product catalog unavailable"))
		return nil
	}
	return catalog
}

// List returns the active catalog for authenticated readers and built-ins in auth-disabled installations.
//
// @Summary List supported products, platforms and generic packs
// @Tags Products
// @Produce json
// @Success 200 {object} products.Summary
// @Failure 401,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /products [get]
// @ID listProducts
func (h *ProductsHandler) List(w http.ResponseWriter, r *http.Request) {
	if c := h.snapshot(w, r); c != nil {
		writeJSON(w, r, http.StatusOK, c.Summary())
	}
}

// Host evaluates stored observations without returning the observations themselves.
//
// @Summary Identify product and platform matches for a host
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
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil || id == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid host ID is required"))
		return
	}
	signals, err := h.Signals(r.Context(), id)
	if apierrors.IsNotFound(err) {
		writeError(w, r, http.StatusNotFound, errors.New("host not found"))
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, errors.New("host evidence unavailable"))
		return
	}
	writeJSON(w, r, http.StatusOK, c.MatchSummary(signals))
}
