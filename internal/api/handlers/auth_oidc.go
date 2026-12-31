// Package handlers — OpenID Connect sign-in for the web UI.
package handlers

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

const (
	// oidcCookiePath scopes the login state cookie to the OIDC endpoints.
	oidcCookiePath = "/api/v1/auth/oidc"
	// Sign-in attempts per client IP and OIDCRateWindow, counted separately
	// for login and callback so one cannot use up the other's budget.
	oidcLoginRateLimit    = 30
	oidcCallbackRateLimit = 30
	// OIDCRateWindow is the rate limit window; CleanupRateLimits should run
	// about this often.
	OIDCRateWindow = time.Minute
	// uiHome is where the browser lands after signing in.
	uiHome = "/"
)

// OIDCFlow runs the provider side of an OIDC sign-in (implemented by auth.OIDC).
type OIDCFlow interface {
	Issuer() string
	BeginLogin(ctx context.Context, remember bool) (authURL, stateCookie string, err error)
	FinishLogin(ctx context.Context, stateCookie, state, code string) (*auth.OIDCLogin, error)
}

// OIDCSessionCreator creates the web UI session for a signed-in OIDC user
// (implemented by auth.Authenticator).
type OIDCSessionCreator interface {
	LoginOIDC(ctx context.Context, id auth.OIDCIdentity, ttl time.Duration) (string, time.Time, error)
	Logout(ctx context.Context, token string) error
}

// OIDCHandler serves GET /api/v1/auth/oidc/login and /callback.
type OIDCHandler struct {
	flow            OIDCFlow
	sessions        OIDCSessionCreator
	loginLimiter    *middleware.RateLimiter
	callbackLimiter *middleware.RateLimiter
	logger          *slog.Logger
}

// NewOIDCHandler creates an OIDCHandler. A nil flow means OIDC sign-in is
// not configured: both endpoints answer 404.
func NewOIDCHandler(flow OIDCFlow, sessions OIDCSessionCreator, logger *slog.Logger) *OIDCHandler {
	if flow != nil {
		logger = logger.With("issuer", flow.Issuer())
	}
	return &OIDCHandler{
		flow:            flow,
		sessions:        sessions,
		loginLimiter:    middleware.NewRateLimiter(oidcLoginRateLimit, OIDCRateWindow),
		callbackLimiter: middleware.NewRateLimiter(oidcCallbackRateLimit, OIDCRateWindow),
		logger:          logger.With("handler", "auth_oidc"),
	}
}

// CleanupRateLimits drops rate limit entries of clients that went quiet.
func (h *OIDCHandler) CleanupRateLimits() {
	h.loginLimiter.Cleanup()
	h.callbackLimiter.Cleanup()
}

// Login handles GET /api/v1/auth/oidc/login.
//
//	@Summary	Start OIDC sign-in
//	@Description	Redirects the browser to the OIDC provider (authorization code flow with PKCE).
//	@Description	The state, nonce and PKCE verifier travel in a short-lived signed HttpOnly cookie.
//	@Description	remember=true makes the resulting session last 30 days instead of 12 hours.
//	@Tags	Auth
//	@Produce	html
//	@Param	remember query bool false "Remember on this device"
//	@Success	302
//	@Failure	404 {string} string "OIDC sign-in is not enabled"
//	@Failure	429 {string} string "Too many sign-in attempts"
//	@Failure	503 {string} string "Provider unavailable"
//	@Router	/auth/oidc/login [get]
//	@ID	startOIDCLogin
func (h *OIDCHandler) Login(w http.ResponseWriter, r *http.Request) {
	if h.flow == nil {
		writeOIDCNotEnabled(w)
		return
	}
	if allowed, delay := h.loginLimiter.Check(middleware.ClientIPFromRequest(r)); !allowed {
		middleware.SetRetryAfter(w, delay)
		writeOIDCPage(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a minute and try again.")
		return
	}
	remember := r.URL.Query().Get("remember") == "true"
	authURL, state, err := h.flow.BeginLogin(r.Context(), remember)
	if err != nil {
		h.logger.Warn("OIDC sign-in could not start", "step", auth.OIDCDiagnostic(err))
		writeOIDCPage(w, http.StatusServiceUnavailable,
			"The sign-in provider is not reachable right now. Try again shortly, or sign in with an API key.")
		return
	}
	http.SetCookie(w, oidcLoginCookie(state, int(auth.OIDCLoginTTL.Seconds())))
	// authURL is the configured issuer's discovered authorization endpoint;
	// no part of it comes from the request, and login takes no return target.
	// nosemgrep: go.lang.security.injection.open-redirect.open-redirect
	http.Redirect(w, r, authURL, http.StatusFound) //nolint:gosec // G710: provider URL from discovery, see above
}

// Callback handles GET /api/v1/auth/oidc/callback.
//
//	@Summary	Complete OIDC sign-in
//	@Description	The provider redirects here. Checks the state, exchanges the code, verifies the
//	@Description	ID token and maps its claims to a role, then sets the session cookie and
//	@Description	redirects to the web UI. Failures render a short HTML page.
//	@Tags	Auth
//	@Produce	html
//	@Param	code query string false "Authorization code"
//	@Param	state query string false "State from the login redirect"
//	@Param	error query string false "Error code from the provider"
//	@Success	302
//	@Failure	400 {string} string "Invalid or expired sign-in"
//	@Failure	403 {string} string "No Scanorama role"
//	@Failure	404 {string} string "OIDC sign-in is not enabled"
//	@Failure	429 {string} string "Too many sign-in attempts"
//	@Failure	502 {string} string "Sign-in could not be verified"
//	@Failure	503 {string} string "Sessions unavailable"
//	@Router	/auth/oidc/callback [get]
//	@ID	completeOIDCLogin
func (h *OIDCHandler) Callback(w http.ResponseWriter, r *http.Request) {
	if h.flow == nil {
		writeOIDCNotEnabled(w)
		return
	}
	// The login state is single-use whatever happens next.
	http.SetCookie(w, oidcLoginCookie("", -1))
	if allowed, delay := h.callbackLimiter.Check(middleware.ClientIPFromRequest(r)); !allowed {
		middleware.SetRetryAfter(w, delay)
		writeOIDCPage(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a minute and try again.")
		return
	}
	q := r.URL.Query()
	if code := q.Get("error"); code != "" {
		h.providerError(w, code)
		return
	}
	var stateCookie string
	if c, err := r.Cookie(auth.OIDCLoginCookieName); err == nil {
		stateCookie = c.Value
	}
	login, err := h.flow.FinishLogin(r.Context(), stateCookie, q.Get("state"), q.Get("code"))
	if err != nil {
		h.loginError(w, err)
		return
	}

	ttl := auth.SessionTTL
	if login.Remember {
		ttl = auth.RememberedSessionTTL
	}
	token, expiresAt, err := h.sessions.LoginOIDC(r.Context(), login.Identity, ttl)
	if err != nil {
		const message = "OIDC session could not be created"
		if clientCanceled(r.Context(), err) {
			h.logger.DebugContext(r.Context(), message, "step", "session creation canceled")
			w.WriteHeader(statusClientClosedRequest)
			return
		}
		status := http.StatusInternalServerError
		if errors.Is(err, auth.ErrSessionsUnavailable) || errors.Is(err, auth.ErrStoreUnavailable) {
			status = http.StatusServiceUnavailable
		}
		h.logger.ErrorContext(r.Context(), message, "status", status)
		writeOIDCPage(w, status, "Signed in, but the session could not be stored. Try again.")
		return
	}
	h.endReplacedSession(r)
	h.logger.Info("Web UI sign-in through OIDC")

	cookie := sessionCookie(r, token) //nolint:gosec // G124: Secure is forced to true on the next line
	// Sign-in through OIDC only runs over https (see oidcLoginCookie).
	cookie.Secure = true
	if login.Remember {
		cookie.Expires = expiresAt
		cookie.MaxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, cookie)
	// Always the UI root: the flow accepts no return target to redirect to.
	http.Redirect(w, r, uiHome, http.StatusFound)
}

func (h *OIDCHandler) providerError(w http.ResponseWriter, code string) {
	code = auth.OIDCErrorCode(code)
	h.logger.Warn("OIDC provider returned an error", "error_code", code)
	if code == "access_denied" {
		writeOIDCPage(w, http.StatusForbidden,
			"The sign-in provider denied access. Ask an administrator to assign you a Scanorama role.")
		return
	}
	writeOIDCPage(w, http.StatusBadRequest, "The sign-in provider reported an error ("+code+"). Try again.")
}

func (h *OIDCHandler) loginError(w http.ResponseWriter, err error) {
	logger := h.logger.With("step", auth.OIDCDiagnostic(err))
	switch {
	case errors.Is(err, auth.ErrOIDCBadState):
		logger.Warn("OIDC callback with invalid or expired state")
		writeOIDCPage(w, http.StatusBadRequest,
			"This sign-in expired or was started in another browser. Start it again.")
	case errors.Is(err, auth.ErrOIDCNoRole):
		logger.Warn("OIDC sign-in without a Scanorama role")
		writeOIDCPage(w, http.StatusForbidden,
			"Your account has no Scanorama role. Ask an administrator to assign you "+
				"Scanorama.Admin, Scanorama.Operator or Scanorama.Reader.")
	case errors.Is(err, auth.ErrOIDCNotReady):
		writeOIDCPage(w, http.StatusServiceUnavailable,
			"The sign-in provider is not reachable right now. Try again shortly, or sign in with an API key.")
	default:
		logger.Warn("OIDC sign-in could not be verified")
		writeOIDCPage(w, http.StatusBadGateway, "The sign-in could not be verified. Try again.")
	}
}

// endReplacedSession ends the session a new sign-in replaces. Best effort.
func (h *OIDCHandler) endReplacedSession(r *http.Request) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	if err := h.sessions.Logout(r.Context(), c.Value); err != nil {
		h.logger.Warn("Could not end the replaced web UI session")
	}
}

// oidcLoginCookie builds the login state cookie. SameSite=Lax, not Strict:
// the callback is a top-level navigation from the provider's site, which
// would not carry a Strict cookie.
//
// Always Secure: config validation only allows an https redirect_url (or
// http on loopback, which browsers treat as a secure context), so the flow
// never runs over plain http.
func oidcLoginCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     auth.OIDCLoginCookieName,
		Value:    value,
		Path:     oidcCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   true,
	}
}

func writeOIDCNotEnabled(w http.ResponseWriter) {
	writeOIDCPage(w, http.StatusNotFound, "Single sign-on is not enabled on this server. Sign in with an API key.")
}

// writeOIDCPage renders a minimal HTML page for a sign-in that did not
// complete; the browser is on a top-level navigation, not an API call.
func writeOIDCPage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Scanorama sign-in</title></head>
<body><h1>Sign-in did not complete</h1><p>%s</p><p><a href="%s">Back to Scanorama</a></p></body></html>
`, html.EscapeString(message), uiHome)
}
