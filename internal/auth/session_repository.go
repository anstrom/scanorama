// Package auth — storage for web UI sessions.
package auth

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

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
	var apiKeyID, configKeyHash, issuer, subject, displayName, username, role sql.NullString
	switch {
	case cred.APIKey != nil:
		apiKeyID = sql.NullString{String: cred.APIKey.ID, Valid: true}
	case cred.OIDC != nil:
		issuer = sql.NullString{String: cred.OIDC.Issuer, Valid: true}
		subject = sql.NullString{String: cred.OIDC.Subject, Valid: true}
		displayName = sql.NullString{String: cred.OIDC.DisplayName, Valid: cred.OIDC.DisplayName != ""}
		username = sql.NullString{String: cred.OIDC.Username, Valid: cred.OIDC.Username != ""}
		role = sql.NullString{String: cred.OIDC.Role, Valid: true}
	default:
		configKeyHash = sql.NullString{String: cred.ConfigKeyHash, Valid: true}
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO ui_sessions (token_hash, api_key_id, config_key_hash, oidc_issuer, oidc_subject,
		                         display_name, preferred_username, role, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		tokenHash, apiKeyID, configKeyHash, issuer, subject, displayName, username, role, expiresAt)
	if err != nil {
		return fmt.Errorf("insert ui session: %w", err)
	}
	return nil
}

// sessionColumns lists the columns scanSession reads, from ui_sessions s
// joined with api_keys k. A database key session reads the current key role.
const sessionColumns = `s.id, s.api_key_id, k.name, s.config_key_hash, s.oidc_issuer, s.oidc_subject,
		       s.display_name, s.preferred_username, CASE WHEN s.api_key_id IS NULL THEN s.role ELSE k.role END AS role,
		       s.created_at, s.expires_at`

// liveSessionCondition keeps sessions that have not expired and whose
// database API key, if any, is active and unexpired. $1 is the current time.
const liveSessionCondition = `s.expires_at > $1
		  AND (s.api_key_id IS NULL
		       OR (k.is_active AND (k.expires_at IS NULL OR k.expires_at > $1)))`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(row rowScanner) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.APIKeyID, &s.APIKeyName, &s.ConfigKeyHash, &s.OIDCIssuer, &s.OIDCSubject,
		&s.DisplayName, &s.Username, &s.Role, &s.CreatedAt, &s.ExpiresAt)
	return s, err
}

// LookupSession returns the live session for tokenHash, or sql.ErrNoRows.
func (r *SessionRepository) LookupSession(ctx context.Context, tokenHash string, now time.Time) (*Session, error) {
	s, err := scanSession(r.db.QueryRowContext(ctx, `
		SELECT `+sessionColumns+`
		FROM ui_sessions s
		LEFT JOIN api_keys k ON k.id = s.api_key_id
		WHERE `+liveSessionCondition+`
		  AND s.token_hash = $2`,
		now, tokenHash))
	if err != nil {
		return nil, fmt.Errorf("lookup ui session: %w", err)
	}
	return &s, nil
}

// ListSessions returns the live sessions, newest first.
func (r *SessionRepository) ListSessions(ctx context.Context, now time.Time) ([]Session, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+sessionColumns+`
		FROM ui_sessions s
		LEFT JOIN api_keys k ON k.id = s.api_key_id
		WHERE `+liveSessionCondition+`
		ORDER BY s.created_at DESC, s.id`,
		now)
	if err != nil {
		return nil, fmt.Errorf("list ui sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Session, 0)
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("scan ui session: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list ui sessions: %w", err)
	}
	return out, nil
}

// DeleteSessionByID removes the session with id and reports whether it
// existed.
func (r *SessionRepository) DeleteSessionByID(ctx context.Context, id string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM ui_sessions WHERE id = $1`, id)
	if err != nil {
		return false, fmt.Errorf("delete ui session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete ui session: %w", err)
	}
	return n > 0, nil
}

// DeleteSession removes the session for tokenHash.
func (r *SessionRepository) DeleteSession(ctx context.Context, tokenHash string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM ui_sessions WHERE token_hash = $1`, tokenHash); err != nil {
		return fmt.Errorf("delete ui session: %w", err)
	}
	return nil
}

// DeleteOIDCSessions removes every session of one OIDC user.
func (r *SessionRepository) DeleteOIDCSessions(ctx context.Context, issuer, subject string) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM ui_sessions WHERE oidc_issuer = $1 AND oidc_subject = $2`, issuer, subject)
	if err != nil {
		return 0, fmt.Errorf("delete oidc user sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete oidc user sessions: %w", err)
	}
	return n, nil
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
