package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

type productIdentityRepository interface {
	Host(context.Context, uuid.UUID, *db.IdentityChange) (*db.IdentityReport, error)
	Snapshot(context.Context) (lifecycle.Snapshot, error)
	SaveSnapshot(context.Context, lifecycle.Snapshot) error
}

// ProductIdentityHandler exposes local inventory separately from schedule
// administration. Only Refresh is allowed to contact the provider.
type ProductIdentityHandler struct {
	AuthEnabled bool
	Repository  productIdentityRepository

	fetchLifecycle func(context.Context) (lifecycle.Snapshot, error)
}

type identityCatalogResponse struct {
	Products []productcatalog.Product `json:"products" validate:"required"`
	Revision string                   `json:"revision" validate:"required"`
}

type identityManualRequest struct {
	Product string `json:"product" validate:"required"`
	Version string `json:"version,omitempty"`
}

// Catalog lists the products targeted by the current ruleset.
//
// @Summary List hardware, operating systems and software
// @Tags Product identities
// @Produce json
// @Success 200 {object} identityCatalogResponse
// @Failure 401,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /identity/catalog [get]
// @ID listIdentityCatalog
func (h *ProductIdentityHandler) Catalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, err := identity.DefaultCatalog()
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("identity catalog unavailable"))
		return
	}
	writeJSON(w, r, http.StatusOK, identityCatalogResponse{Products: c.Products(), Revision: c.Revision()})
}

// The router authenticates keys and role sessions. Never allow anonymous
// provider refreshes or trusted data imports on an auth-disabled server.
func (h *ProductIdentityHandler) access(w http.ResponseWriter, r *http.Request, admin bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if admin {
		caller, role := privateCatalogCaller(r.Context())
		if !h.AuthEnabled || caller == "" || (role != "" && role != auth.RoleAdmin) {
			writeError(w, r, http.StatusForbidden, errors.New("administrator authentication required"))
			return false
		}
	}
	if h.Repository == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("identity repository unavailable"))
		return false
	}
	return true
}

// Host returns the local identity history and its current interpretation.
//
// @Summary Read current product identities, evidence history and lifecycle findings
// @Tags Product identities
// @Produce json
// @Param id path string true "Host ID" format(uuid)
// @Success 200 {object} db.IdentityReport
// @Failure 400,401,404,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/identities [get]
// @ID getHostIdentities
func (h *ProductIdentityHandler) Host(w http.ResponseWriter, r *http.Request) {
	if h.access(w, r, false) {
		h.report(w, r, nil)
	}
}

func (h *ProductIdentityHandler) report(w http.ResponseWriter, r *http.Request, change *db.IdentityChange) {
	id, ok := productHostID(w, r)
	if !ok {
		return
	}
	if change != nil {
		caller, _ := privateCatalogCaller(r.Context())
		change.Actor = "anonymous"
		if caller != "" {
			change.Actor = fmt.Sprintf("operator:%x", sha256.Sum256([]byte(caller)))
		}
	}
	report, err := h.Repository.Host(r.Context(), id, change)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, r, http.StatusNotFound, errors.New("host not found"))
	case errors.Is(err, db.ErrInvalidIdentity):
		writeError(w, r, http.StatusBadRequest, errors.New("invalid product, observation or decision"))
	case err != nil:
		writeError(w, r, http.StatusInternalServerError, errors.New("host identities unavailable"))
	default:
		writeJSON(w, r, http.StatusOK, report)
	}
}

// Manual records an operator observation without changing the underlying scan data.
//
// @Summary Record a host product and optional version
// @Tags Product identities
// @Accept json
// @Produce json
// @Param id path string true "Host ID" format(uuid)
// @Param body body identityManualRequest true "Record a host product and optional version"
// @Success 200 {object} db.IdentityReport
// @Failure 400,401,403,404,413,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/identities/manual [post]
// @ID addManualIdentity
func (h *ProductIdentityHandler) Manual(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, false) {
		return
	}
	var b identityManualRequest
	if err := parseJSON(r, &b); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	if b.Product == "" || !identityText(b.Product, b.Version) {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid manual product or version"))
		return
	}
	manual := identity.Evidence{Signal: "manual", Name: b.Product, Version: b.Version}
	h.report(w, r, &db.IdentityChange{Manual: &manual})
}

// Decide appends a review of an existing identification.
//
// @Summary Review a claim from an observation of this host
// @Description The server assigns the decision ID, actor and timestamp.
// @Tags Product identities
// @Accept json
// @Produce json
// @Param id path string true "Host ID" format(uuid)
// @Param body body identity.Decision true "Review a claim from an observation of this host"
// @Success 200 {object} db.IdentityReport
// @Failure 400,401,403,404,413,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /hosts/{id}/identities/decisions [post]
// @ID recordIdentityDecision
func (h *ProductIdentityHandler) Decide(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, false) {
		return
	}
	var d identity.Decision
	if err := parseJSON(r, &d); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	// All audit metadata comes from the server.
	d.Actor, d.ID, d.DecidedAt = "", "", time.Time{}
	if !identityText(d.BasisObservation, d.Component, d.Product, d.Field, d.Value, d.Verdict, d.Supersedes) {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid decision fields"))
		return
	}
	h.report(w, r, &db.IdentityChange{Decision: &d})
}

// Import accepts structured evidence for a single host or endpoint.
//
// @Summary Import one trusted structured observation
// @Description Supply the current host address. The server assigns ID, source, scope and host ID.
// @Tags Product identities
// @Accept json
// @Produce json
// @Param id path string true "Host ID" format(uuid)
// @Param body body identity.Observation true "Import one trusted structured observation"
// @Success 200 {object} db.IdentityReport
// @Failure 400,401,403,404,413,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /admin/identity/hosts/{id}/observations [post]
// @ID importIdentityObservation
func (h *ProductIdentityHandler) Import(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, true) {
		return
	}
	var o identity.Observation
	if err := parseJSON(r, &o); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	// Never take provenance or the inventory namespace from a report.
	o.ID, o.Source, o.Subject.Scope, o.Subject.HostID = "", "", "", ""
	if !validIdentityImport(&o) {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid observation location, time or evidence"))
		return
	}
	h.report(w, r, &db.IdentityChange{Import: &o})
}

func identityText(values ...string) bool {
	const maxField = 512
	for _, s := range values {
		if len(s) > maxField || strings.TrimSpace(s) != s || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

var identityDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validIdentityImport(o *identity.Observation) bool {
	const maxSignals = 64
	if o.ObservedAt.IsZero() || o.ObservedAt.After(time.Now()) || len(o.Evidence) > maxSignals ||
		!validIdentityLocation(&o.Subject, o.State) {
		return false
	}
	if o.State == "closed" {
		return len(o.Evidence) == 0
	}
	for _, e := range o.Evidence {
		if e.Name == "" || !identityText(e.Name, e.Version, e.Build, e.Edition, e.PackageSource) {
			return false
		}
		switch e.Signal {
		case "hardware", "os":
			if o.Subject.Port != 0 {
				return false
			}
		case "imported-server", "imported-application", "service":
			if o.Subject.Port == 0 {
				return false
			}
		case "software":
		default:
			return false
		}
	}
	return len(o.Evidence) > 0
}

func validIdentityLocation(s *identity.Subject, state string) bool {
	const maxPort = 65535
	const maxDNSName = 253
	addr, err := netip.ParseAddr(s.Address)
	if err != nil || addr.Zone() != "" {
		return false
	}
	s.Address = addr.Unmap().String()
	if s.Port == 0 {
		return state == "" && s.Transport == "" && s.VirtualHost == ""
	}
	if s.Port < 1 || s.Port > maxPort || (s.Transport != "tcp" && s.Transport != "udp") {
		return false
	}
	if s.VirtualHost == "" {
		return state == "open" || state == "closed"
	}
	s.VirtualHost = strings.TrimSuffix(strings.ToLower(s.VirtualHost), ".")
	for label := range strings.SplitSeq(s.VirtualHost, ".") {
		if !identityDNSLabel.MatchString(label) {
			return false
		}
	}
	return state == "open" && len(s.VirtualHost) <= maxDNSName
}

// ExportSnapshot returns the current portable schedule file.
//
// @Summary Export the active lifecycle snapshot
// @Tags Product identities
// @Produce json
// @Success 200 {object} lifecycle.Snapshot
// @Failure 401,403,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /admin/identity/snapshot [get]
// @ID exportLifecycleSnapshot
func (h *ProductIdentityHandler) ExportSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, true) {
		return
	}
	h.activeSnapshot(w, r)
}

func (h *ProductIdentityHandler) activeSnapshot(w http.ResponseWriter, r *http.Request) {
	s, err := h.Repository.Snapshot(r.Context())
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("lifecycle snapshot unavailable"))
		return
	}
	writeJSON(w, r, http.StatusOK, s)
}

// ImportSnapshot validates an offline export before it can replace the active schedule.
//
// @Summary Import a trusted lifecycle snapshot for offline use
// @Description Import preserves the original fetch time and returns the active snapshot.
// @Tags Product identities
// @Accept json
// @Produce json
// @Param body body lifecycle.Snapshot true "Import a trusted lifecycle snapshot for offline use"
// @Success 200 {object} lifecycle.Snapshot
// @Failure 400,401,403,413,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /admin/identity/snapshot [put]
// @ID importLifecycleSnapshot
func (h *ProductIdentityHandler) ImportSnapshot(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, true) {
		return
	}
	limit := min(maxRequestBodySize(r), lifecycle.MaxSnapshotBytes)
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, r, http.StatusRequestEntityTooLarge, requestBodyTooLarge(limit))
		return
	}
	if err != nil {
		writeError(w, r, http.StatusBadRequest, errors.New("unreadable lifecycle snapshot"))
		return
	}
	s, err := lifecycle.Decode(data)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, errors.New("invalid lifecycle snapshot"))
		return
	}
	h.saveSnapshot(w, r, s)
}

// Refresh requests public lifecycle schedules without sending inventory data.
//
// @Summary Fetch and save public lifecycle schedules
// @Description Contacts endoflife.date for the fixed public schedule list.
// @Tags Product identities
// @Produce json
// @Success 200 {object} lifecycle.Snapshot
// @Failure 400,401,403,413,500,502,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /admin/identity/refresh [post]
// @ID refreshLifecycleSnapshot
func (h *ProductIdentityHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	if !h.access(w, r, true) {
		return
	}
	if err := parseOptionalJSON(r, &struct{}{}); err != nil {
		writePrivateCatalogParseError(w, r, err)
		return
	}
	fetch := h.fetchLifecycle
	if fetch == nil {
		fetch = lifecycle.Fetch
	}
	s, err := fetch(r.Context())
	if err != nil {
		writeError(w, r, http.StatusBadGateway, errors.New("lifecycle provider unavailable"))
		return
	}
	h.saveSnapshot(w, r, s)
}

func (h *ProductIdentityHandler) saveSnapshot(w http.ResponseWriter, r *http.Request, s lifecycle.Snapshot) {
	if err := h.Repository.SaveSnapshot(r.Context(), s); err != nil {
		writeError(w, r, http.StatusInternalServerError, errors.New("lifecycle snapshot was not saved"))
		return
	}
	// An older import cannot replace a newer schedule. Return the active
	// snapshot from storage, never the contents of the incoming request.
	h.activeSnapshot(w, r)
}
