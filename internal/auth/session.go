// Package auth — web UI sessions.
//
// The web UI signs in once and then authenticates with an HttpOnly session
// cookie, so no credential is kept in browser storage. Today a session is
// created from an API key; an OIDC login can later create the same session.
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
)

// Credential identifies what authenticated a request: a database API key
// (APIKey set) or a static key from config (ConfigKeyHash set to its derived
// identifier, see configKeyID).
type Credential struct {
	APIKey        *APIKeyInfo
	ConfigKeyHash string
}

// Session is a stored web UI session.
type Session struct {
	APIKeyID      sql.NullString
	ConfigKeyHash sql.NullString
	ExpiresAt     time.Time
}

// KeyValidator validates database API keys (implemented by APIKeyRepository).
type KeyValidator interface {
	ValidateAPIKey(apiKey string) (*APIKeyInfo, error)
}

// SessionStore persists web UI sessions (implemented by SessionRepository).
type SessionStore interface {
	CreateSession(ctx context.Context, tokenHash string, cred Credential, expiresAt time.Time) error
	// LookupSession returns sql.ErrNoRows when the session does not exist, has
	// expired, or its database API key is revoked or expired.
	LookupSession(ctx context.Context, tokenHash string, now time.Time) (*Session, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)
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

// Enabled reports whether API authentication is turned on.
func (a *Authenticator) Enabled() bool { return a.enabled }

// ValidateKey checks an API key against database keys first, then config keys.
func (a *Authenticator) ValidateKey(apiKey string) (Credential, bool) {
	if apiKey == "" {
		return Credential{}, false
	}
	if a.keys != nil {
		if info, err := a.keys.ValidateAPIKey(apiKey); err == nil {
			return Credential{APIKey: info}, true
		}
	}
	for _, k := range a.configKeys {
		if subtle.ConstantTimeCompare([]byte(k.key), []byte(apiKey)) == 1 {
			return Credential{ConfigKeyHash: k.id}, true
		}
	}
	return Credential{}, false
}

// Login validates apiKey and creates a session lasting ttl. It returns the
// session token (to be set as the cookie value) and its expiry.
func (a *Authenticator) Login(ctx context.Context, apiKey string, ttl time.Duration) (string, time.Time, error) {
	if a.sessions == nil {
		return "", time.Time{}, ErrSessionsUnavailable
	}
	cred, ok := a.ValidateKey(apiKey)
	if !ok {
		return "", time.Time{}, ErrInvalidCredentials
	}
	if cred.APIKey == nil && cred.ConfigKeyHash == "" {
		return "", time.Time{}, fmt.Errorf("config key cannot start web sessions")
	}
	now := a.now()
	// Opportunistic cleanup; a failure here must not block sign-in.
	_, _ = a.sessions.DeleteExpiredSessions(ctx, now)

	token, err := newSessionToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt := now.Add(ttl)
	if err := a.sessions.CreateSession(ctx, HashToken(token), cred, expiresAt); err != nil {
		return "", time.Time{}, fmt.Errorf("create session: %w", err)
	}
	return token, expiresAt, nil
}

// ValidateSession reports whether token names a live session whose
// credential is still valid.
func (a *Authenticator) ValidateSession(ctx context.Context, token string) bool {
	if a.sessions == nil || token == "" {
		return false
	}
	s, err := a.sessions.LookupSession(ctx, HashToken(token), a.now())
	if err != nil {
		return false
	}
	if s.ConfigKeyHash.Valid {
		_, ok := a.configKeyIDs[s.ConfigKeyHash.String]
		return ok
	}
	return s.APIKeyID.Valid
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

func newSessionToken() (string, error) {
	b := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// SessionRepository stores web UI sessions in PostgreSQL.
type SessionRepository struct {
	db *db.DB
}

// NewSessionRepository creates a SessionRepository.
func NewSessionRepository(database *db.DB) *SessionRepository {
	return &SessionRepository{db: database}
}

// CreateSession stores a session bound to cred.
func (r *SessionRepository) CreateSession(
	ctx context.Context, tokenHash string, cred Credential, expiresAt time.Time,
) error {
	var apiKeyID, configKeyHash sql.NullString
	if cred.APIKey != nil {
		apiKeyID = sql.NullString{String: cred.APIKey.ID, Valid: true}
	} else {
		configKeyHash = sql.NullString{String: cred.ConfigKeyHash, Valid: true}
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO ui_sessions (token_hash, api_key_id, config_key_hash, expires_at)
		VALUES ($1, $2, $3, $4)`,
		tokenHash, apiKeyID, configKeyHash, expiresAt)
	if err != nil {
		return fmt.Errorf("insert ui session: %w", err)
	}
	return nil
}

// LookupSession returns the live session for tokenHash, or sql.ErrNoRows.
func (r *SessionRepository) LookupSession(ctx context.Context, tokenHash string, now time.Time) (*Session, error) {
	var s Session
	err := r.db.QueryRowContext(ctx, `
		SELECT s.api_key_id, s.config_key_hash, s.expires_at
		FROM ui_sessions s
		LEFT JOIN api_keys k ON k.id = s.api_key_id
		WHERE s.token_hash = $1
		  AND s.expires_at > $2
		  AND (s.api_key_id IS NULL
		       OR (k.is_active AND (k.expires_at IS NULL OR k.expires_at > $2)))`,
		tokenHash, now).Scan(&s.APIKeyID, &s.ConfigKeyHash, &s.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("lookup ui session: %w", err)
	}
	return &s, nil
}

// DeleteSession removes the session for tokenHash.
func (r *SessionRepository) DeleteSession(ctx context.Context, tokenHash string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM ui_sessions WHERE token_hash = $1`, tokenHash); err != nil {
		return fmt.Errorf("delete ui session: %w", err)
	}
	return nil
}

// DeleteExpiredSessions removes sessions that expired before now.
func (r *SessionRepository) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM ui_sessions WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("delete expired ui sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired ui sessions: %w", err)
	}
	return n, nil
}
