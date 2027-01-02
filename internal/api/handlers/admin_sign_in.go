package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

// SignInSettings is an explicit allowlist of settings for the Admin page.
type SignInSettings struct {
	AuthRequired         bool             `json:"auth_required"`
	EnvironmentVariables []string         `json:"environment_variables"`
	SingleSignOn         SingleSignOn     `json:"single_sign_on"`
	Roles                []SignInRole     `json:"roles"`
	Connection           SignInConnection `json:"connection"`
}

// SingleSignOn describes the configured provider without its credentials.
type SingleSignOn struct {
	Enabled         bool     `json:"enabled"`
	Issuer          string   `json:"issuer"`
	ClientID        string   `json:"client_id"`
	RedirectURL     string   `json:"redirect_url"`
	Scopes          []string `json:"scopes"`
	ButtonLabel     string   `json:"button_label"`
	ClientSecretSet bool     `json:"client_secret_set"`
	RoleClaim       string   `json:"role_claim"`
}

// SignInRole pairs the server's role capabilities with provider claim values.
type SignInRole struct {
	Role         string   `json:"role" enums:"admin,operator,readonly"`
	Label        string   `json:"label"`
	Capabilities []string `json:"capabilities"`
	ClaimValues  []string `json:"claim_values"`
}

// SignInConnection is also the result returned by Test connection.
type SignInConnection struct {
	State     string     `json:"state" enums:"unchecked,connected,unreachable"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	FullCheck bool       `json:"full_check"`
}

// SignInProvider supplies the connection state without exposing settings.
type SignInProvider interface {
	Connection() auth.OIDCConnection
	TestConnection(context.Context) auth.OIDCConnection
}

// SignInHandler serves the read-only settings and the provider check.
type SignInHandler struct {
	settings SignInSettings
	provider SignInProvider
	limiter  *middleware.RateLimiter
}

// NewSignInHandler uses one rate limit per provider, shared by all admins.
func NewSignInHandler(settings SignInSettings, provider SignInProvider) *SignInHandler {
	return &SignInHandler{
		settings: settings, provider: provider,
		limiter: middleware.NewRateLimiter(1, auth.DefaultOIDCSignInTimeout),
	}
}

// SignInRoles lists every built-in role, even without a mapping.
func SignInRoles(roleMap map[string]string) []SignInRole {
	roles := []SignInRole{
		{Role: auth.RoleAdmin, Label: "Admin"},
		{Role: auth.RoleOperator, Label: "Operator"},
		{Role: auth.RoleReadonly, Label: "Read-only"},
	}
	for i := range roles {
		role := &roles[i]
		role.Capabilities = auth.RoleCapabilities(role.Role)
		role.ClaimValues = make([]string, 0)
		for claim, mapped := range roleMap {
			if mapped == role.Role {
				role.ClaimValues = append(role.ClaimValues, claim)
			}
		}
		slices.Sort(role.ClaimValues)
	}
	return roles
}

// Get returns the sign-in settings and the last provider check.
//
//	@Summary	Show sign-in settings
//	@Tags		Admin
//	@Produce	json
//	@Success	200 {object} SignInSettings
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Router		/admin/sign-in [get]
//	@ID			getSignInSettings
//	@Security	ApiKeyAuth
func (h *SignInHandler) Get(w http.ResponseWriter, r *http.Request) {
	settings := h.settings
	settings.Connection = SignInConnection{State: "unchecked"}
	if h.provider != nil {
		settings.Connection = signInConnection(h.provider.Connection())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, settings)
}

// Test checks whether discovery and signing keys are available.
//
//	@Summary	Test the configured sign-in provider
//	@Description	Checks discovery and signing keys without signing in.
//	@Description	The 200 response reports the outcome of the check.
//	@Tags		Admin
//	@Produce	json
//	@Success	200 {object} SignInConnection
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	429 {object} ErrorResponse
//	@Router		/admin/sign-in/test [post]
//	@ID			testSignInConnection
//	@Security	ApiKeyAuth
func (h *SignInHandler) Test(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		writeError(w, r, http.StatusBadRequest, errors.New("the connection test takes no parameters or body"))
		return
	}
	if h.provider == nil {
		writeError(w, r, http.StatusNotFound, errors.New("single sign-on is not enabled"))
		return
	}
	if allowed, delay := h.limiter.Check("provider"); !allowed {
		middleware.SetRetryAfter(w, delay)
		writeError(w, r, http.StatusTooManyRequests, errors.New("wait a moment before testing the connection again"))
		return
	}
	result := h.provider.TestConnection(r.Context())
	if r.Context().Err() == nil {
		writeJSON(w, r, http.StatusOK, signInConnection(result))
	}
}

func signInConnection(result auth.OIDCConnection) SignInConnection {
	if result.CheckedAt.IsZero() {
		return SignInConnection{State: "unchecked"}
	}
	state := "connected"
	if result.Reason != "" {
		state = "unreachable"
	}
	return SignInConnection{
		State: state, CheckedAt: &result.CheckedAt, Reason: result.Reason, FullCheck: result.FullCheck,
	}
}
