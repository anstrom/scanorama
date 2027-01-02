// Package auth — OpenID Connect sign-in for the web UI.
//
// The flow is the authorization code flow with PKCE, scanorama acting as a
// confidential client. BeginLogin returns the provider URL to redirect to and
// a sealed login state (state, nonce, PKCE verifier) for a short-lived
// cookie; FinishLogin checks the state, exchanges the code, verifies the ID
// token and maps its claims to a role. Tokens and codes are never logged.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	// OIDCLoginCookieName carries the sealed login state between the login
	// redirect and the callback.
	OIDCLoginCookieName = "scanorama_oidc_login"
	// OIDCLoginTTL is how long a started sign-in may take to come back.
	OIDCLoginTTL = 10 * time.Minute
	// DefaultOIDCRoleClaim is the ID token claim read for roles: Entra app roles.
	DefaultOIDCRoleClaim = "roles"

	// oidcClockSkew is the tolerance for the ID token's expiry.
	oidcClockSkew = 60 * time.Second
	// oidcHTTPTimeout bounds every request to the provider.
	oidcHTTPTimeout = 15 * time.Second
	// DefaultOIDCSignInTimeout is the default for OIDCSettings.SignInTimeout.
	DefaultOIDCSignInTimeout = oidcHTTPTimeout
	// Discovery retries back off from oidcRetryMin to oidcRetryMax.
	oidcRetryMin = 5 * time.Second
	oidcRetryMax = 5 * time.Minute

	oidcRandomBytes = 32
	// oidcStateKeyLabel derives the login state's HMAC key from the client
	// secret, so the key survives restarts and is the same on every
	// instance sharing a secret, without another setting.
	oidcStateKeyLabel = "scanorama/oidc-login-state/v1"
)

// oidcSigningAlgs are the ID token signature algorithms accepted. none and
// the HMAC algorithms are never accepted.
var oidcSigningAlgs = []string{oidc.RS256, oidc.ES256}

var (
	// ErrOIDCNotReady means provider discovery has not succeeded yet.
	ErrOIDCNotReady = errors.New("oidc provider not available")
	// ErrOIDCBadState means the callback's state does not match a login this
	// browser started, or the login expired.
	ErrOIDCBadState = errors.New("oidc login state invalid or expired")
	// ErrOIDCNoRole means the ID token maps to no role.
	ErrOIDCNoRole = errors.New("no scanorama role in the id token")
	// ErrOIDCInvalidToken means the code exchange or ID token verification failed.
	ErrOIDCInvalidToken = errors.New("oidc sign-in could not be verified")
)

// DefaultOIDCScopes are requested when none are configured.
func DefaultOIDCScopes() []string { return []string{oidc.ScopeOpenID, "profile", "email"} }

// DefaultOIDCRoleMap maps the Entra app roles to the system roles.
func DefaultOIDCRoleMap() map[string]string {
	return map[string]string{
		"Scanorama.Admin":    RoleAdmin,
		"Scanorama.Operator": RoleOperator,
		"Scanorama.Reader":   RoleReadonly,
	}
}

// OIDCSettings configures an OIDC client. Empty Scopes, RoleClaim and
// RoleMap take the defaults.
type OIDCSettings struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	RoleClaim    string
	RoleMap      map[string]string
	// SignInTimeout bounds all provider requests of one BeginLogin or
	// FinishLogin call together, so that the caller can still answer the
	// browser when the provider hangs. Zero uses DefaultOIDCSignInTimeout.
	SignInTimeout time.Duration
	// HTTPClient talks to the provider; nil uses a client with a timeout.
	HTTPClient *http.Client
	// Now is the clock for login state and token expiry; nil uses time.Now.
	Now func() time.Time
}

// OIDCLogin is a completed sign-in.
type OIDCLogin struct {
	Identity OIDCIdentity
	Remember bool
}

// OIDC is an OpenID Connect client for web UI sign-in.
type OIDC struct {
	settings OIDCSettings
	stateKey []byte
	logger   *slog.Logger
	now      func() time.Time

	mu         sync.RWMutex
	verifier   *oidc.IDTokenVerifier
	oauth      *oauth2.Config
	connection OIDCConnection
}

// NewOIDC builds an OIDC client. It does not contact the provider: call
// Discover or StartDiscovery.
func NewOIDC(settings OIDCSettings, logger *slog.Logger) (*OIDC, error) {
	if settings.Issuer == "" || settings.ClientID == "" || settings.RedirectURL == "" {
		return nil, fmt.Errorf("oidc needs an issuer, a client id and a redirect url")
	}
	if settings.ClientSecret == "" {
		return nil, fmt.Errorf("oidc needs a client secret")
	}
	if len(settings.Scopes) == 0 {
		settings.Scopes = DefaultOIDCScopes()
	}
	if settings.RoleClaim == "" {
		settings.RoleClaim = DefaultOIDCRoleClaim
	}
	if len(settings.RoleMap) == 0 {
		settings.RoleMap = DefaultOIDCRoleMap()
	}
	for claim, role := range settings.RoleMap {
		if !IsSessionRole(role) {
			return nil, fmt.Errorf("oidc role_map %q: %w %q", claim, ErrUnknownRole, role)
		}
	}
	if settings.HTTPClient == nil {
		settings.HTTPClient = &http.Client{Timeout: oidcHTTPTimeout}
	}
	if settings.SignInTimeout <= 0 {
		settings.SignInTimeout = DefaultOIDCSignInTimeout
	}
	if settings.Now == nil {
		settings.Now = time.Now
	}
	mac := hmac.New(sha256.New, []byte(settings.ClientSecret))
	mac.Write([]byte(oidcStateKeyLabel))
	if logger == nil {
		logger = slog.Default()
	}
	return &OIDC{
		settings: settings,
		stateKey: mac.Sum(nil),
		logger:   logger.With("component", "oidc"),
		now:      settings.Now,
	}, nil
}

// Issuer returns the configured issuer URL.
func (o *OIDC) Issuer() string { return o.settings.Issuer }

// Ready reports whether discovery has succeeded.
func (o *OIDC) Ready() bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.verifier != nil
}

func (o *OIDC) clientContext(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, o.settings.HTTPClient)
}

// Discover fetches the provider's discovery document once. The issuer it
// reports must equal the configured one exactly.
func (o *OIDC) Discover(ctx context.Context) error {
	provider, err := o.discover(ctx, o.settings.HTTPClient)
	o.recordConnection(ctx, provider, err, false)
	if err == nil && ctx.Err() != nil {
		return ErrOIDCNotReady
	}
	return err
}

func (o *OIDC) discover(ctx context.Context, client *http.Client) (*oidc.Provider, error) {
	discoveryCtx, response := statusContext(ctx, client)
	provider, err := oidc.NewProvider(discoveryCtx, o.settings.Issuer)
	if err != nil {
		d := &oidcDiagnostic{step: "oidc discovery", status: response.status}
		var mismatch *oidc.IssuerMismatchError
		if errors.As(err, &mismatch) {
			d.step += ": issuer mismatch"
		}
		return nil, d
	}
	return provider, nil
}

// installProvider is called with mu held. Keep the current verifier and
// its cached keys once sign-in is ready.
func (o *OIDC) installProvider(ctx context.Context, provider *oidc.Provider) {
	verifier := provider.VerifierContext(o.clientContext(context.WithoutCancel(ctx)), &oidc.Config{
		ClientID:             o.settings.ClientID,
		SupportedSigningAlgs: oidcSigningAlgs,
		// Accept a token up to oidcClockSkew past its expiry.
		Now: func() time.Time { return o.now().Add(-oidcClockSkew) },
	})
	cfg := &oauth2.Config{
		ClientID:     o.settings.ClientID,
		ClientSecret: o.settings.ClientSecret,
		RedirectURL:  o.settings.RedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       o.settings.Scopes,
	}
	o.verifier, o.oauth = verifier, cfg
}

// StartDiscovery runs Discover in the background until it succeeds or ctx
// ends, backing off between attempts. A provider that is down at startup
// only delays OIDC sign-in; it never stops the server.
func (o *OIDC) StartDiscovery(ctx context.Context) {
	go func() {
		delay := oidcRetryMin
		for {
			err := o.Discover(ctx)
			if err == nil {
				o.logger.Info("OIDC provider discovered", "issuer", o.settings.Issuer)
				return
			}
			o.logger.Warn("OIDC discovery failed; retrying",
				"issuer", o.settings.Issuer, "error", err, "retry_in", delay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, oidcRetryMax)
		}
	}()
}

func (o *OIDC) client(ctx context.Context) (*oidc.IDTokenVerifier, *oauth2.Config, error) {
	o.mu.RLock()
	verifier, cfg := o.verifier, o.oauth
	o.mu.RUnlock()
	if verifier != nil {
		return verifier, cfg, nil
	}
	// Discovery is still retrying in the background; try once now so a
	// recovered provider works without waiting for the next retry.
	if err := o.Discover(ctx); err != nil {
		o.logger.Warn("OIDC provider unavailable", "issuer", o.settings.Issuer, "error", err)
		return nil, nil, ErrOIDCNotReady
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.verifier, o.oauth, nil
}

// loginState is sealed into the login cookie.
type loginState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Remember bool   `json:"r"`
	Expires  int64  `json:"e"`
}

// BeginLogin starts a sign-in. It returns the provider URL to redirect the
// browser to and the sealed login state for the OIDCLoginCookieName cookie.
func (o *OIDC) BeginLogin(ctx context.Context, remember bool) (authURL, stateCookie string, err error) {
	ctx, cancel := context.WithTimeout(ctx, o.settings.SignInTimeout)
	defer cancel()
	_, cfg, err := o.client(ctx)
	if err != nil {
		return "", "", err
	}
	st := loginState{
		Verifier: oauth2.GenerateVerifier(),
		Remember: remember,
		Expires:  o.now().Add(OIDCLoginTTL).Unix(),
	}
	if st.State, err = randomToken(); err != nil {
		return "", "", err
	}
	if st.Nonce, err = randomToken(); err != nil {
		return "", "", err
	}
	sealed, err := o.seal(st)
	if err != nil {
		return "", "", err
	}
	authURL = cfg.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier))
	return authURL, sealed, nil
}

// FinishLogin completes a sign-in from the callback's state and code and the
// login cookie's value. It returns ErrOIDCNotReady when the provider does not
// answer within SignInTimeout.
func (o *OIDC) FinishLogin(ctx context.Context, stateCookie, state, code string) (*OIDCLogin, error) {
	st, err := o.open(stateCookie)
	if err != nil {
		return nil, err
	}
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(st.State)) != 1 {
		return nil, ErrOIDCBadState
	}
	if code == "" {
		return nil, invalidToken("token exchange: no authorization code")
	}
	idToken, err := o.fetchIDToken(ctx, code, st.Verifier)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(st.Nonce)) != 1 {
		return nil, invalidToken("verification: nonce mismatch")
	}
	identity, err := o.identity(idToken)
	if err != nil {
		return nil, err
	}
	return &OIDCLogin{Identity: identity, Remember: st.Remember}, nil
}

// fetchIDToken exchanges code for an ID token and verifies it, within
// SignInTimeout for all provider requests together.
func (o *OIDC) fetchIDToken(ctx context.Context, code, pkceVerifier string) (*oidc.IDToken, error) {
	ctx, cancel := context.WithTimeout(ctx, o.settings.SignInTimeout)
	defer cancel()
	verifier, cfg, err := o.client(ctx)
	if err != nil {
		return nil, err
	}
	exchangeCtx, response := statusContext(ctx, o.settings.HTTPClient)
	tok, err := cfg.Exchange(exchangeCtx, code, oauth2.VerifierOption(pkceVerifier))
	if err != nil && ctx.Err() != nil {
		return nil, o.noAnswer("token exchange", ctx.Err())
	}
	if err != nil {
		d := sanitizeExchangeError(err)
		if d.status == 0 {
			d.status = response.status
		}
		return nil, fmt.Errorf("%w: %w", ErrOIDCInvalidToken, d)
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		d := &oidcDiagnostic{step: "token exchange: missing id_token", status: response.status}
		return nil, fmt.Errorf("%w: %w", ErrOIDCInvalidToken, d)
	}
	idToken, err := verifier.Verify(o.clientContext(ctx), rawIDToken)
	if err != nil && ctx.Err() != nil {
		return nil, o.noAnswer("key fetch", ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOIDCInvalidToken, verificationDiagnostic(err))
	}
	return idToken, nil
}

// noAnswer reports a provider that did not answer request within the sign-in's
// time.
func (o *OIDC) noAnswer(request string, err error) error {
	o.logger.Warn("OIDC provider did not answer in time",
		"issuer", o.settings.Issuer, "request", request, "error", err)
	return ErrOIDCNotReady
}

func invalidToken(step string) error {
	return fmt.Errorf("%w: %w", ErrOIDCInvalidToken, &oidcDiagnostic{step: step})
}

// idClaims are the ID token claims kept besides the role claim.
type idClaims struct {
	AZP               string `json:"azp"`
	OID               string `json:"oid"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Email             string `json:"email"`
}

func (o *OIDC) identity(idToken *oidc.IDToken) (OIDCIdentity, error) {
	var c idClaims
	var all map[string]any
	if err := idToken.Claims(&c); err != nil {
		return OIDCIdentity{}, invalidToken("claims")
	}
	if err := idToken.Claims(&all); err != nil {
		return OIDCIdentity{}, invalidToken("claims")
	}
	// With several audiences the token must name us as the party it was
	// issued to (OpenID Connect Core 3.1.3.7).
	if len(idToken.Audience) > 1 && c.AZP != o.settings.ClientID {
		return OIDCIdentity{}, invalidToken("claims: azp does not name this client")
	}
	role := o.mapRole(all[o.settings.RoleClaim])
	if role == "" {
		return OIDCIdentity{}, ErrOIDCNoRole
	}
	// Entra's sub is pairwise per application; oid is the user's stable id
	// across the tenant. Other providers have only sub.
	subject := c.OID
	if subject == "" {
		subject = idToken.Subject
	}
	if subject == "" {
		return OIDCIdentity{}, invalidToken("claims: no subject")
	}
	display := firstNonEmpty(c.Name, c.PreferredUsername, c.Email, subject)
	return OIDCIdentity{
		Issuer: idToken.Issuer, Subject: subject, DisplayName: display, Username: c.PreferredUsername, Role: role,
	}, nil
}

// mapRole returns the most privileged role any claim value maps to, or "".
func (o *OIDC) mapRole(claim any) string {
	var values []string
	switch v := claim.(type) {
	case string:
		values = []string{v}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
	}
	role := ""
	for _, v := range values {
		if mapped, ok := o.settings.RoleMap[v]; ok {
			role = HigherRole(role, mapped)
		}
	}
	return role
}

func (o *OIDC) seal(st loginState) (string, error) {
	payload, err := json.Marshal(st)
	if err != nil {
		return "", fmt.Errorf("seal login state: %w", err)
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	return body + "." + base64.RawURLEncoding.EncodeToString(o.sign(body)), nil
}

func (o *OIDC) open(sealed string) (loginState, error) {
	body, sig, ok := strings.Cut(sealed, ".")
	if !ok {
		return loginState{}, ErrOIDCBadState
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(gotSig, o.sign(body)) {
		return loginState{}, ErrOIDCBadState
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return loginState{}, ErrOIDCBadState
	}
	var st loginState
	if err := json.Unmarshal(payload, &st); err != nil {
		return loginState{}, ErrOIDCBadState
	}
	if o.now().Unix() > st.Expires {
		return loginState{}, ErrOIDCBadState
	}
	return st, nil
}

func (o *OIDC) sign(body string) []byte {
	mac := hmac.New(sha256.New, o.stateKey)
	mac.Write([]byte(body))
	return mac.Sum(nil)
}

func randomToken() (string, error) {
	b := make([]byte, oidcRandomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
