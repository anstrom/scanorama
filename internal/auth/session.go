// Package auth — web UI sessions.
//
// The web UI signs in once and then authenticates with an HttpOnly session
// cookie, so no credential is kept in browser storage. A session is created
// from an API key (Login) or an OpenID Connect sign-in (LoginOIDC).
package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	// SessionCookieName is the cookie that carries the web UI session token.
	SessionCookieName = "scanorama_session"
	// SessionTTL is the lifetime of a session that is not remembered.
	SessionTTL = 12 * time.Hour
	// RememberedSessionTTL is the lifetime of a "remember on this device" session.
	RememberedSessionTTL = 30 * 24 * time.Hour

	sessionTokenBytes = 32

	// Config keys are operator-chosen and may be weak, so the identifier a
	// session stores for one is slow-hashed. It is derived once per key at
	// startup; requests only do map lookups.
	configKeyIDSalt       = "scanorama/ui-session/config-key/v1"
	configKeyIDIterations = 100_000
	configKeyIDBytes      = 32
)

var (
	// ErrInvalidCredentials means the supplied API key is not valid.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrSessionsUnavailable means sessions cannot be stored (no database).
	ErrSessionsUnavailable = errors.New("sessions require a database")
	// ErrStoreUnavailable means the database could not answer, so whether a key
	// or session is valid is unknown.
	ErrStoreUnavailable = errors.New("credential store unavailable")
	// ErrSessionNotFound means no live session has the given token or id.
	ErrSessionNotFound = errors.New("session not found")
	// ErrUnknownRole means a credential carries a role that is not one of
	// RoleAdmin, RoleOperator or RoleReadonly.
	ErrUnknownRole = errors.New("unknown role")
)

// Session methods reported by SessionInfo.
const (
	SessionMethodAPIKey = "api_key"
	SessionMethodOIDC   = "oidc"
)

// Credential identifies what authenticated a request: a database API key
// (APIKey set), a static key from config (ConfigKeyHash set to its derived
// identifier, see configKeyID) or an OIDC sign-in (OIDC set).
type Credential struct {
	APIKey        *APIKeyInfo
	ConfigKeyHash string
	Role          string
	OIDC          *OIDCIdentity
}

// OIDCIdentity is a user signed in through an OpenID Connect provider. Only
// these fields of the ID token are kept.
type OIDCIdentity struct {
	Issuer      string
	Subject     string
	DisplayName string
	// Username is the preferred_username claim (Entra: the UPN), if any.
	Username string
	Role     string
}

// Session is a stored web UI session.
type Session struct {
	ID            string
	APIKeyID      sql.NullString
	APIKeyName    sql.NullString
	ConfigKeyHash sql.NullString
	OIDCIssuer    sql.NullString
	OIDCSubject   sql.NullString
	DisplayName   sql.NullString
	Username      sql.NullString
	Role          sql.NullString // OIDC role or the current role joined from api_keys
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// SessionInfo describes a live web UI session and the role that limits it.
type SessionInfo struct {
	ID          string `json:"id"`
	Method      string `json:"auth_method"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role" enums:"admin,operator,readonly"`
	APIKeyID    string `json:"-"`
	// Subject and Username identify an OIDC user (empty for API keys).
	Subject  string `json:"oidc_subject,omitempty"`
	Username string `json:"preferred_username,omitempty"`
	// Identity is the same for every session of one user or key; see IdentityOf.
	Identity  string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// KeyValidator validates database API keys (implemented by APIKeyRepository).
type KeyValidator interface {
	// ValidateAPIKey returns ErrInvalidCredentials when no active key matches.
	// Any other error means the key could not be checked.
	ValidateAPIKey(ctx context.Context, apiKey string) (*APIKeyInfo, error)
	LookupActiveAPIKeyRole(ctx context.Context, id string, now time.Time) (string, error)
}

// SessionStore persists web UI sessions (implemented by SessionRepository).
type SessionStore interface {
	CreateSession(ctx context.Context, tokenHash string, cred Credential, expiresAt time.Time) error
	// LookupSession returns sql.ErrNoRows when the session does not exist, has
	// expired, or its database API key is revoked or expired.
	LookupSession(ctx context.Context, tokenHash string, now time.Time) (*Session, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)
	// ListSessions returns the sessions that have not expired, newest first.
	ListSessions(ctx context.Context, now time.Time) ([]Session, error)
	// DeleteSessionByID removes the session with id and reports whether one
	// existed.
	DeleteSessionByID(ctx context.Context, id string) (bool, error)
	// DeleteOIDCSessions removes every session of the OIDC user issuer and
	// subject name, and returns how many there were.
	DeleteOIDCSessions(ctx context.Context, issuer, subject string) (int64, error)
}

// HashToken returns the hex SHA-256 of a session token. Tokens are 256-bit
// random values, so a fast unsalted hash is sufficient for them (and only
// for them: see configKeyID for operator-chosen keys).
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// configKeyID derives the identifier stored in a session for a config key.
func configKeyID(key string) (string, error) {
	dk, err := pbkdf2.Key(sha256.New, key, []byte(configKeyIDSalt), configKeyIDIterations, configKeyIDBytes)
	if err != nil {
		return "", fmt.Errorf("derive config key id: %w", err)
	}
	return hex.EncodeToString(dk), nil
}

type configKey struct {
	key string
	id  string // empty if derivation failed; the key then cannot start sessions
}

// Authenticator validates API keys and web UI sessions. One instance is
// shared by the authentication middleware and the session endpoints.
type Authenticator struct {
	enabled      bool
	configKeys   []configKey
	configKeyIDs map[string]struct{}
	keys         KeyValidator
	sessions     SessionStore
	oidcIssuer   string
	now          func() time.Time
}

// NewAuthenticator builds an Authenticator over the static config keys and,
// when database is non-nil, database API keys and session storage.
func NewAuthenticator(enabled bool, configKeys []string, database *db.DB) *Authenticator {
	var keys KeyValidator
	var sessions SessionStore
	if database != nil {
		keys = NewAPIKeyRepository(database)
		sessions = NewSessionRepository(database)
	}
	return NewAuthenticatorWith(enabled, configKeys, keys, sessions)
}

// NewAuthenticatorWith builds an Authenticator from explicit dependencies;
// keys and sessions may be nil.
func NewAuthenticatorWith(
	enabled bool, configKeys []string, keys KeyValidator, sessions SessionStore,
) *Authenticator {
	keysWithIDs := make([]configKey, 0, len(configKeys))
	ids := make(map[string]struct{}, len(configKeys))
	for _, k := range configKeys {
		id, err := configKeyID(k)
		if err == nil {
			ids[id] = struct{}{}
		}
		keysWithIDs = append(keysWithIDs, configKey{key: k, id: id})
	}
	return &Authenticator{
		enabled:      enabled,
		configKeys:   keysWithIDs,
		configKeyIDs: ids,
		keys:         keys,
		sessions:     sessions,
		now:          func() time.Time { return time.Now().UTC() },
	}
}

// WithOIDCIssuer accepts OIDC sessions from issuer. Sessions from any other
// issuer, or all OIDC sessions when it is never called, are rejected, so
// turning OIDC off in the config ends its sessions.
func (a *Authenticator) WithOIDCIssuer(issuer string) *Authenticator {
	a.oidcIssuer = issuer
	return a
}

// Enabled reports whether API authentication is turned on.
func (a *Authenticator) Enabled() bool { return a.enabled }

// ValidateKey checks an API key against database keys first, then config keys.
// It returns ErrInvalidCredentials when the key is neither, ErrStoreUnavailable
// when it is not a config key and the database could not be asked, and the
// error of ctx when that ended first. Config keys keep working while the
// database is down.
func (a *Authenticator) ValidateKey(ctx context.Context, apiKey string) (Credential, error) {
	if apiKey == "" {
		return Credential{}, ErrInvalidCredentials
	}
	invalid := ErrInvalidCredentials
	if a.keys != nil {
		info, err := a.keys.ValidateAPIKey(ctx, apiKey)
		if err == nil {
			if info == nil || !IsSessionRole(info.Role) {
				return Credential{}, ErrInvalidCredentials
			}
			return Credential{APIKey: info, Role: info.Role}, nil
		}
		if !errors.Is(err, ErrInvalidCredentials) {
			invalid = fmt.Errorf("validate API key: %w: %w", ErrStoreUnavailable, err)
		}
	}
	for _, k := range a.configKeys {
		if k.id != "" && subtle.ConstantTimeCompare([]byte(k.key), []byte(apiKey)) == 1 {
			return Credential{ConfigKeyHash: k.id, Role: RoleAdmin}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("validate API key: %w", err)
	}
	return Credential{}, invalid
}

// CurrentKeyRole rechecks the key that authenticated an existing connection
// using its identifier. Config identifiers are valid for the life of this
// authenticator. Database keys keep their identity until revoked or expired.
func (a *Authenticator) CurrentKeyRole(ctx context.Context, cred Credential) (string, error) {
	if cred.APIKey == nil {
		if _, ok := a.configKeyIDs[cred.ConfigKeyHash]; ok {
			return RoleAdmin, nil
		}
		return "", ErrInvalidCredentials
	}
	role, err := a.keys.LookupActiveAPIKeyRole(ctx, cred.APIKey.ID, a.now())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", ErrInvalidCredentials
	case err != nil:
		return "", storeError(ctx, "check API key role", err)
	case !IsSessionRole(role):
		return "", ErrInvalidCredentials
	default:
		return role, nil
	}
}

// storeError describes a failed database call as ErrStoreUnavailable, unless it
// failed because ctx ended.
func storeError(ctx context.Context, action string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", action, ctxErr)
	}
	return fmt.Errorf("%s: %w: %w", action, ErrStoreUnavailable, err)
}

// Login validates apiKey and creates a session lasting ttl. It returns the
// session token (to be set as the cookie value) and its expiry.
func (a *Authenticator) Login(ctx context.Context, apiKey string, ttl time.Duration) (string, time.Time, error) {
	if a.sessions == nil {
		return "", time.Time{}, ErrSessionsUnavailable
	}
	cred, err := a.ValidateKey(ctx, apiKey)
	if err != nil {
		return "", time.Time{}, err
	}
	return a.createSession(ctx, cred, ttl)
}

// LoginOIDC creates a session lasting ttl for a user the OIDC callback has
// verified and mapped to a role.
func (a *Authenticator) LoginOIDC(
	ctx context.Context, id OIDCIdentity, ttl time.Duration,
) (string, time.Time, error) {
	if a.sessions == nil {
		return "", time.Time{}, ErrSessionsUnavailable
	}
	if !IsSessionRole(id.Role) {
		return "", time.Time{}, fmt.Errorf("%w: %q", ErrUnknownRole, id.Role)
	}
	if id.Issuer == "" || id.Subject == "" {
		return "", time.Time{}, fmt.Errorf("oidc identity needs an issuer and a subject")
	}
	return a.createSession(ctx, Credential{OIDC: &id}, ttl)
}

func (a *Authenticator) createSession(
	ctx context.Context, cred Credential, ttl time.Duration,
) (string, time.Time, error) {
	now := a.now()
	// Opportunistic cleanup; a failure here must not block sign-in.
	_, _ = a.sessions.DeleteExpiredSessions(ctx, now)

	token, err := newSessionToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt := now.Add(ttl)
	if err := a.sessions.CreateSession(ctx, HashToken(token), cred, expiresAt); err != nil {
		return "", time.Time{}, storeError(ctx, "create session", err)
	}
	return token, expiresAt, nil
}

// ValidateSession reports whether token names a live session whose
// credential is still valid.
func (a *Authenticator) ValidateSession(ctx context.Context, token string) bool {
	_, err := a.Session(ctx, token)
	return err == nil
}

// Session returns the live session named by token. It returns
// ErrSessionNotFound when there is none or its credential is no longer valid,
// ErrStoreUnavailable when the database could not be asked, and the error of
// ctx when that ended first.
func (a *Authenticator) Session(ctx context.Context, token string) (*SessionInfo, error) {
	if a.sessions == nil || token == "" {
		return nil, ErrSessionNotFound
	}
	s, err := a.sessions.LookupSession(ctx, HashToken(token), a.now())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, storeError(ctx, "look up session", err)
	}
	info, ok := a.sessionInfo(s)
	if !ok {
		return nil, ErrSessionNotFound
	}
	return &info, nil
}

// sessionInfo describes s, or reports false when its credential no longer
// counts: a config key removed from the config, or an OIDC issuer that is no
// longer configured.
func (a *Authenticator) sessionInfo(s *Session) (SessionInfo, bool) {
	info := SessionInfo{ID: s.ID, Method: SessionMethodAPIKey, CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt}
	switch {
	case s.OIDCSubject.Valid:
		if a.oidcIssuer == "" || s.OIDCIssuer.String != a.oidcIssuer || !IsSessionRole(s.Role.String) {
			return info, false
		}
		info.Method = SessionMethodOIDC
		info.Identity = IdentityOf("oidc", s.OIDCIssuer.String, s.OIDCSubject.String)
		info.DisplayName = s.DisplayName.String
		info.Role = s.Role.String
		info.Subject = s.OIDCSubject.String
		info.Username = s.Username.String
		return info, true
	case s.ConfigKeyHash.Valid:
		if _, ok := a.configKeyIDs[s.ConfigKeyHash.String]; !ok {
			return info, false
		}
		info.Role = RoleAdmin
		info.DisplayName = "Config API key"
		info.Identity = IdentityOf("config-key", s.ConfigKeyHash.String)
		return info, true
	case s.APIKeyID.Valid:
		if !s.Role.Valid || !IsSessionRole(s.Role.String) {
			return info, false
		}
		info.Role = s.Role.String
		info.APIKeyID = s.APIKeyID.String
		info.DisplayName = s.APIKeyName.String
		info.Identity = IdentityOf("key", s.APIKeyID.String)
		return info, true
	}
	return info, false
}

// IdentityOf names a user or key by its kind and the identifiers its sessions
// are stored with, so that other records can tell who made them. Never pass a
// key itself: a configured key has the identifier from configKeyID.
func IdentityOf(kind string, ids ...string) string {
	return kind + " " + strings.Join(ids, " ")
}

// ListSessions returns the live, valid web UI sessions, newest first.
func (a *Authenticator) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	out := make([]SessionInfo, 0)
	if a.sessions == nil {
		return out, nil
	}
	rows, err := a.sessions.ListSessions(ctx, a.now())
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	for i := range rows {
		if info, ok := a.sessionInfo(&rows[i]); ok {
			out = append(out, info)
		}
	}
	return out, nil
}

// RevokeSession ends the session with id. It returns ErrSessionNotFound when
// there is none.
func (a *Authenticator) RevokeSession(ctx context.Context, id string) error {
	if a.sessions == nil {
		return ErrSessionNotFound
	}
	found, err := a.sessions.DeleteSessionByID(ctx, id)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if !found {
		return ErrSessionNotFound
	}
	return nil
}

// Logout deletes the session named by token. Unknown tokens are not an error.
func (a *Authenticator) Logout(ctx context.Context, token string) error {
	if a.sessions == nil || token == "" {
		return nil
	}
	if err := a.sessions.DeleteSession(ctx, HashToken(token)); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// RevokeUserSessions ends every session of the OIDC user subject (of the
// configured issuer), e.g. after a demotion or removal in the provider: roles
// are fixed at sign-in. It returns how many sessions ended.
func (a *Authenticator) RevokeUserSessions(ctx context.Context, subject string) (int64, error) {
	if a.sessions == nil || a.oidcIssuer == "" || subject == "" {
		return 0, nil
	}
	n, err := a.sessions.DeleteOIDCSessions(ctx, a.oidcIssuer, subject)
	if err != nil {
		return 0, fmt.Errorf("revoke user sessions: %w", err)
	}
	return n, nil
}

func newSessionToken() (string, error) {
	b := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
