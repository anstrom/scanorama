// Package handlers — admin management of web UI sessions.
package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/auth"
)

// SessionAdmin lists and revokes web UI sessions (implemented by
// auth.Authenticator).
type SessionAdmin interface {
	ListSessions(ctx context.Context) ([]auth.SessionInfo, error)
	RevokeSession(ctx context.Context, id string) error
	RevokeUserSessions(ctx context.Context, subject string) (int64, error)
}

// AuthSessionsHandler serves GET and DELETE /auth/sessions and DELETE
// /auth/sessions/{id}.
// The authentication middleware limits both to admins.
type AuthSessionsHandler struct {
	sessions SessionAdmin
	logger   *slog.Logger
}

// NewAuthSessionsHandler creates an AuthSessionsHandler.
func NewAuthSessionsHandler(s SessionAdmin, logger *slog.Logger) *AuthSessionsHandler {
	return &AuthSessionsHandler{sessions: s, logger: logger.With("handler", "auth_sessions")}
}

// WebSession is a live web UI session.
type WebSession struct {
	ID          string `json:"id"`
	AuthMethod  string `json:"auth_method" enums:"api_key,oidc"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role,omitempty" enums:"admin,operator,readonly"`
	// OIDCSubject is the OIDC user's stable ID (Entra: oid); pass it to
	// DELETE /auth/sessions?subject= to end all of the user's sessions.
	OIDCSubject string `json:"oidc_subject,omitempty"`
	// PreferredUsername is the OIDC user's preferred_username (Entra: UPN).
	PreferredUsername string    `json:"preferred_username,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	ExpiresAt         time.Time `json:"expires_at"`
}

// RevokedSessions is the response of DELETE /auth/sessions.
type RevokedSessions struct {
	Revoked int64 `json:"revoked"`
}

// WebSessionList is the response of GET /auth/sessions.
type WebSessionList struct {
	Sessions []WebSession `json:"sessions"`
}

// ListSessions handles GET /api/v1/auth/sessions.
//
//	@Summary	List web UI sessions
//	@Description	Lists the live web UI sessions, newest first. Admin only.
//	@Tags	Auth
//	@Produce	json
//	@Success	200 {object} WebSessionList
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Router	/auth/sessions [get]
//	@ID	listAuthSessions
func (h *AuthSessionsHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	infos, err := h.sessions.ListSessions(r.Context())
	if err != nil {
		h.logger.Error("Listing web UI sessions failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to list sessions"))
		return
	}
	out := WebSessionList{Sessions: make([]WebSession, 0, len(infos))}
	for i := range infos {
		s := &infos[i]
		out.Sessions = append(out.Sessions, WebSession{
			ID: s.ID, AuthMethod: s.Method, DisplayName: s.DisplayName, Role: s.Role,
			OIDCSubject: s.Subject, PreferredUsername: s.Username,
			CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt,
		})
	}
	writeJSON(w, r, http.StatusOK, out)
}

// RevokeSession handles DELETE /api/v1/auth/sessions/{id}.
//
//	@Summary	Revoke a web UI session
//	@Description	Ends a web UI session, e.g. of a user removed in the identity provider, before it
//	@Description	expires. Admin only.
//	@Tags	Auth
//	@Param	id path string true "Session ID" format(uuid)
//	@Success	204
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Router	/auth/sessions/{id} [delete]
//	@ID	revokeAuthSession
func (h *AuthSessionsHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid session id"))
		return
	}
	err = h.sessions.RevokeSession(r.Context(), id.String())
	switch {
	case errors.Is(err, auth.ErrSessionNotFound):
		writeError(w, r, http.StatusNotFound, fmt.Errorf("session not found"))
		return
	case err != nil:
		h.logger.Error("Revoking a web UI session failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to revoke session"))
		return
	}
	h.logger.Info("Web UI session revoked", "session_id", id.String(),
		"request_id", getRequestIDFromContext(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}

// RevokeUserSessions handles DELETE /api/v1/auth/sessions?subject=...
//
//	@Summary	Revoke all sessions of an OIDC user
//	@Description	Ends every web UI session of the OIDC user with this subject (oidc_subject in
//	@Description	GET /auth/sessions). Roles are fixed at sign-in, so use it after demoting or removing
//	@Description	a user in the identity provider. Admin only.
//	@Tags	Auth
//	@Produce	json
//	@Param	subject query string true "OIDC subject"
//	@Success	200 {object} RevokedSessions
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Router	/auth/sessions [delete]
//	@ID	revokeUserAuthSessions
func (h *AuthSessionsHandler) RevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	subject := strings.TrimSpace(r.URL.Query().Get("subject"))
	if subject == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("subject is required"))
		return
	}
	n, err := h.sessions.RevokeUserSessions(r.Context(), subject)
	if err != nil {
		h.logger.Error("Revoking a user's web UI sessions failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to revoke sessions"))
		return
	}
	h.logger.Info("Web UI sessions of a user revoked", "subject", subject, "count", n,
		"request_id", getRequestIDFromContext(r.Context()))
	writeJSON(w, r, http.StatusOK, RevokedSessions{Revoked: n})
}
