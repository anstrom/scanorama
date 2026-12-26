// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements TLS certificate endpoints.
package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	maxExpiryDays     = 90
	defaultExpiryDays = 30
)

// CertificateHandler handles TLS certificate endpoints.
type CertificateHandler struct {
	repo    *db.BannerRepository
	names   *services.HostNamer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewCertificateHandler creates a new CertificateHandler.
func NewCertificateHandler(repo *db.BannerRepository, logger *slog.Logger, m *metrics.Registry) *CertificateHandler {
	return &CertificateHandler{
		repo:    repo,
		logger:  logger.With("handler", "certificates"),
		metrics: m,
	}
}

// WithHostNames sets what resolves the display names of the hosts shown.
func (h *CertificateHandler) WithHostNames(names *services.HostNamer) *CertificateHandler {
	h.names = names
	return h
}

// nameHosts sets the display name of each certificate's host.
func (h *CertificateHandler) nameHosts(ctx context.Context, certs []db.ExpiringCertificate) error {
	named := make([]services.NamedHost, 0, len(certs))
	for i := range certs {
		cert := &certs[i]
		id, err := uuid.Parse(cert.HostID)
		if err != nil {
			return fmt.Errorf("host ID of a certificate: %w", err)
		}
		named = append(named, services.NamedHost{ID: id, IPAddress: cert.HostIP, Name: &cert.HostName})
	}
	return h.names.SetNames(ctx, named)
}

// GetExpiringCertificates handles GET /api/v1/certificates/expiring
//
//	@Summary	List expiring TLS certificates
//	@Description	Returns certificates expiring within the specified lookahead window (default 30 days, max 90),
//	@Description	and expired ones. A certificate, expired or not, is left out once its host is gone or
//	@Description	the latest port scan found its port closed.
//	@Description	Each entry has the host's IP address, display name and stored hostname, and when the
//	@Description	certificate was last observed.
//	@Tags	certificates
//	@Produce	json
//	@Param	days  query  int  false  "Lookahead window in days (1–90, default 30)"
//	@Success	200 {object} db.ExpiringCertificatesResponse
//	@Failure	400  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/certificates/expiring [get]
//	@ID	getExpiringCertificates
func (h *CertificateHandler) GetExpiringCertificates(w http.ResponseWriter, r *http.Request) {
	days := defaultExpiryDays
	if raw := r.URL.Query().Get("days"); raw != "" {
		var err error
		days, err = parsePositiveInt(raw)
		if err != nil || days < 1 {
			writeError(w, r, http.StatusBadRequest,
				fmt.Errorf("days must be a positive integer between 1 and %d", maxExpiryDays))
			return
		}
		if days > maxExpiryDays {
			writeError(w, r, http.StatusBadRequest,
				fmt.Errorf("days must not exceed %d", maxExpiryDays))
			return
		}
	}

	certs, err := h.repo.ListExpiringCertificatesWithHosts(r.Context(), days)
	if err != nil {
		h.logger.Error("failed to list expiring certificates", "error", err)
		writeError(w, r, http.StatusInternalServerError,
			fmt.Errorf("failed to list expiring certificates: %w", err))
		return
	}
	if err := h.nameHosts(r.Context(), certs); err != nil {
		h.logger.Error("failed to name hosts of expiring certificates", "error", err)
		writeError(w, r, http.StatusInternalServerError,
			fmt.Errorf("failed to name hosts of expiring certificates: %w", err))
		return
	}

	writeJSON(w, r, http.StatusOK, db.ExpiringCertificatesResponse{
		Certificates: certs,
		Days:         days,
	})
}

// parsePositiveInt parses a decimal integer string. Returns an error for
// non-numeric input but does not enforce sign; callers check the value.
func parsePositiveInt(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
