// Package handlers — web UI session endpoints.
package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/auth"
)

// SessionAuthenticator is the subset of auth.Authenticator the session
// endpoints need.
type SessionAuthenticator interface {
	Enabled() bool
	Session(ctx context.Context, token string) (*auth.SessionInfo, error)
	Login(ctx context.Context, apiKey string, ttl time.Duration) (string, time.Time, error)
	Logout(ctx context.Context, token string) error
}

// errAuthStoreUnavailable is what clients see when the database could not be
// asked about their credentials; the cause is only logged.
var errAuthStoreUnavailable = errors.New("the database is not available; try again shortly")

// AuthSessionHandler serves GET/POST/DELETE /api/v1/auth/session.
type AuthSessionHandler struct {
	auth      SessionAuthenticator
	logger    *slog.Logger
	oidcLabel string // non-empty when OIDC sign-in is enabled
}

// NewAuthSessionHandler creates an AuthSessionHandler.
func NewAuthSessionHandler(a SessionAuthenticator, logger *slog.Logger) *AuthSessionHandler {
	return &AuthSessionHandler{auth: a, logger: logger.With("handler", "auth_session")}
}

// WithOIDC reports OIDC sign-in as enabled, with label completing the
// "Sign in with ..." button.
func (h *AuthSessionHandler) WithOIDC(label string) *AuthSessionHandler {
	h.oidcLabel = label
	return h
}

// AuthSessionResponse describes the caller's web UI session.
type AuthSessionResponse struct {
	// AuthEnabled is false when the server does not require authentication.
	AuthEnabled bool `json:"auth_enabled"`
	// Authenticated is true when the request carries a valid session cookie.
	Authenticated bool `json:"authenticated"`
	// OIDCEnabled is true when the web UI can sign in through OIDC
	// (GET /auth/oidc/login).
	OIDCEnabled bool `json:"oidc_enabled"`
	// OIDCButtonLabel completes "Sign in with ..." when OIDC is enabled.
	OIDCButtonLabel string `json:"oidc_button_label,omitempty"`
	// User is who the session belongs to, when authenticated.
	User *SessionUser `json:"user,omitempty"`
}

// SessionUser is the signed-in user of a web UI session.
type SessionUser struct {
	// DisplayName is the OIDC user's name, or the API key's name.
	DisplayName string `json:"display_name"`
	// AuthMethod is how the session was created: api_key or oidc.
	AuthMethod string `json:"auth_method" enums:"api_key,oidc"`
	// Role is the OIDC user's role (admin, operator, readonly). Empty for API
	// key sessions, which are not limited by a role.
	Role string `json:"role,omitempty" enums:"admin,operator,readonly"`
}

// CreateSessionRequest is the body for POST /api/v1/auth/session.
type CreateSessionRequest struct {
	APIKey   string `json:"api_key"`
	Remember bool   `json:"remember"`
}

// GetSession handles GET /api/v1/auth/session.
//
//	@Summary	Web UI session state
//	@Description	Reports whether authentication is enabled, whether the request carries a valid
//	@Description	session cookie and, if so, who is signed in, and whether OIDC sign-in is offered.
//	@Description	Public: the web UI calls it on load to decide whether to prompt.
//	@Tags	Auth
//	@Produce	json
//	@Success	200 {object} AuthSessionResponse
//	@Failure	503 {object} ErrorResponse "The session could not be checked; try again"
//	@Router	/auth/session [get]
//	@ID	getAuthSession
func (h *AuthSessionHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	resp := AuthSessionResponse{AuthEnabled: h.auth.Enabled()}
	if resp.AuthEnabled {
		resp.OIDCEnabled = h.oidcLabel != ""
		resp.OIDCButtonLabel = h.oidcLabel
		if c, err := r.Cookie(auth.SessionCookieName); err == nil {
			info, err := h.auth.Session(r.Context(), c.Value)
			switch {
			case err == nil:
				resp.Authenticated = true
				resp.User = &SessionUser{DisplayName: info.DisplayName, AuthMethod: info.Method, Role: info.Role}
			case clientCanceled(r, err):
				w.WriteHeader(statusClientClosedRequest)
				return
			case !errors.Is(err, auth.ErrSessionNotFound):
				h.logger.Error("Web UI session could not be checked", "error", err)
				writeError(w, r, http.StatusServiceUnavailable, errAuthStoreUnavailable)
				return
			}
		}
	}
	writeJSON(w, r, http.StatusOK, resp)
}

// CreateSession handles POST /api/v1/auth/session: it exchanges an API key
// for an HttpOnly session cookie.
//
//	@Summary	Sign in to the web UI
//	@Description	Validates an API key and sets an HttpOnly, SameSite=Strict session cookie
//	@Description	(scanorama_session). Sessions last 12h, or 30 days with remember=true, and end
//	@Description	when the key is revoked.
//	@Tags	Auth
//	@Accept	json
//	@Produce	json
//	@Param	body body CreateSessionRequest  true  "API key"
//	@Success	200 {object} AuthSessionResponse
//	@Failure	400   {object} ErrorResponse
//	@Failure	401   {object} ErrorResponse
//	@Failure	403   {object} ErrorResponse
//	@Failure	500   {object} ErrorResponse
//	@Failure	503   {object} ErrorResponse
//	@Router	/auth/session [post]
//	@ID	createAuthSession
func (h *AuthSessionHandler) CreateSession(w http.ResponseWriter, r *http.Request) {
	if !h.auth.Enabled() {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("authentication is disabled"))
		return
	}
	var req CreateSessionRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	key := strings.TrimSpace(req.APIKey)
	if key == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("api_key is required"))
		return
	}

	ttl := auth.SessionTTL
	if req.Remember {
		ttl = auth.RememberedSessionTTL
	}
	token, expiresAt, err := h.auth.Login(r.Context(), key, ttl)
	switch {
	case clientCanceled(r, err):
		h.logger.Debug("Client canceled web UI sign-in", "request_id", getRequestIDFromContext(r.Context()))
		w.WriteHeader(statusClientClosedRequest)
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		h.logger.Warn("Web UI sign-in with invalid key", "request_id", getRequestIDFromContext(r.Context()))
		writeError(w, r, http.StatusUnauthorized, fmt.Errorf("invalid API key"))
		return
	case errors.Is(err, auth.ErrStoreUnavailable):
		h.logger.Error("Web UI sign-in failed", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, errAuthStoreUnavailable)
		return
	case errors.Is(err, auth.ErrSessionsUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, err)
		return
	case err != nil:
		h.logger.Error("Web UI sign-in failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to create session"))
		return
	}

	h.endPreviousSession(r)

	cookie := sessionCookie(r, token) //nolint:gosec // Secure set by sessionCookie when served over HTTPS
	if req.Remember {
		// A remembered session survives browser restarts; otherwise the
		// cookie is a browser-session cookie and the server TTL still applies.
		cookie.Expires = expiresAt
		cookie.MaxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, cookie)
	writeJSON(w, r, http.StatusOK, AuthSessionResponse{AuthEnabled: true, Authenticated: true})
}

// endPreviousSession ends the session a re-sign-in replaces, so it does not
// linger until expiry. Best effort: failure must not block the new sign-in.
func (h *AuthSessionHandler) endPreviousSession(r *http.Request) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	if err := h.auth.Logout(r.Context(), c.Value); err != nil {
		h.logger.Warn("Could not end the replaced web UI session", "error", err)
	}
}

// DeleteSession handles DELETE /api/v1/auth/session (sign out). The cookie is
// cleared even when ending the server-side session fails, so this browser is
// signed out either way; the 500 tells the client the session may outlive it.
//
//	@Summary	Sign out of the web UI
//	@Description	Ends the session named by the session cookie and clears the cookie.
//	@Tags	Auth
//	@Success	204
//	@Failure	403  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Router	/auth/session [delete]
//	@ID	deleteAuthSession
func (h *AuthSessionHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	cleared := sessionCookie(r, "") //nolint:gosec // Secure set by sessionCookie when served over HTTPS
	cleared.MaxAge = -1
	http.SetCookie(w, cleared)

	if c, err := r.Cookie(auth.SessionCookieName); err == nil {
		if err := h.auth.Logout(r.Context(), c.Value); err != nil {
			h.logger.Error("Web UI sign-out failed", "error", err)
			writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to end session"))
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// sessionCookie builds the session cookie. Secure is set only when the client
// connection is HTTPS: browsers drop Secure cookies on plain HTTP, which would
// make sign-in impossible on a LAN deployment without TLS.
func sessionCookie(r *http.Request, value string) *http.Cookie {
	// Secure follows isHTTPS, which is true on every HTTPS request; false only on plain-HTTP LAN installs.
	// nosemgrep: go.lang.security.audit.net.cookie-missing-secure.cookie-missing-secure
	return &http.Cookie{ //nolint:gosec // G124: Secure is conditional by design, see above
		Name:     auth.SessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isHTTPS(r),
	}
}

// isHTTPS reports whether the client reached us over TLS, directly or via a
// TLS-terminating reverse proxy that sets X-Forwarded-Proto (the nginx in
// front of a production install sends $scheme). Any hop of a comma-separated
// or repeated header counts.
//
// Unlike X-Forwarded-For, the header is honored from any peer, not only from
// api.trusted_proxies: it can only add Secure, never remove it from a TLS
// connection, and a client that forges it over plain HTTP only gets a cookie
// its own browser refuses. Requiring a trusted peer would instead drop Secure
// on HTTPS whenever trusted_proxies is left unset behind a proxy.
//
// Because it trusts a client-supplied header, use it only to add the cookie
// Secure flag. Never base a redirect, an absolute or OIDC callback URL, or any
// security decision on it.
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	for _, v := range r.Header.Values("X-Forwarded-Proto") {
		for _, proto := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(proto), "https") {
				return true
			}
		}
	}
	return false
}
