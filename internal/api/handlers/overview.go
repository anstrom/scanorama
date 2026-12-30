package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	queryParamSince     = "since"
	defaultChangesLimit = 50
	maxChangesLimit     = 200
	// recentHostAge is how long after its first sighting a host counts as new.
	recentHostAge = 7 * 24 * time.Hour
)

// OverviewServicer builds the landing page's address map and change list;
// *services.OverviewService implements it.
type OverviewServicer interface {
	AddressMap(ctx context.Context, newSince time.Time) (*services.AddressMap, error)
	HostChanges(ctx context.Context, since time.Time, limit int) (*services.HostChanges, error)
}

// OverviewHandler serves the read models behind the landing page.
type OverviewHandler struct {
	service OverviewServicer
	logger  *slog.Logger
	now     func() time.Time
}

// NewOverviewHandler creates an OverviewHandler.
func NewOverviewHandler(service OverviewServicer, logger *slog.Logger) *OverviewHandler {
	return &OverviewHandler{service: service, logger: logger.With("handler", "overview"), now: time.Now}
}

// GetAddressMap handles GET /api/v1/networks/address-map.
//
//	@Summary		Get the address map of every active network
//	@Description	Returns each active network divided into cells, with the state of the cells that
//	@Description	hold a host. A cell is one address in IPv4 networks up to /22 and a block of
//	@Description	addresses in larger ones; an IPv6 network has one cell per known host. A host
//	@Description	first seen in the last 7 days is new.
//	@Tags			Networks
//	@Produce		json
//	@Success		200	{object}	services.AddressMap
//	@Failure		401	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/networks/address-map [get]
//	@ID				getAddressMap
func (h *OverviewHandler) GetAddressMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.service.AddressMap(r.Context(), h.readTime(r.Context()).UTC().Add(-recentHostAge))
	if err != nil {
		handleDatabaseError(w, r, err, "get", "address map", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, m)
}

// ListHostChanges handles GET /api/v1/hosts/changes.
//
//	@Summary		List recent host changes
//	@Description	Returns the hosts found, marked gone, or seen again after being gone since a point
//	@Description	in time, newest first. Each host appears once, for the state it is in now. The
//	@Description	counts cover every change, also those beyond limit.
//	@Tags			Hosts
//	@Produce		json
//	@Param			since	query		string	false	"Start of the period, RFC 3339 (default 7 days ago)"
//	@Param			limit	query		int		false	"Maximum changes (default 50, max 200)"
//	@Success		200		{object}	services.HostChanges
//	@Failure		400		{object}	ErrorResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/hosts/changes [get]
//	@ID				listHostChanges
func (h *OverviewHandler) ListHostChanges(w http.ResponseWriter, r *http.Request) {
	limit, err := getQueryParamInt(r, queryParamLimit, defaultChangesLimit)
	if err != nil || limit < 1 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("limit must be a positive integer"))
		return
	}
	since := h.readTime(r.Context()).UTC().Add(-recentHostAge)
	if value := r.URL.Query().Get(queryParamSince); value != "" {
		if since, err = time.Parse(time.RFC3339, value); err != nil {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("since must be an RFC 3339 timestamp"))
			return
		}
	}

	changes, err := h.service.HostChanges(r.Context(), since, min(limit, maxChangesLimit))
	if err != nil {
		handleDatabaseError(w, r, err, "list", "host changes", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, changes)
}

func (h *OverviewHandler) readTime(ctx context.Context) time.Time {
	if db.InventoryFrom(ctx) != nil {
		return db.InventoryTime(ctx)
	}
	return h.now()
}
