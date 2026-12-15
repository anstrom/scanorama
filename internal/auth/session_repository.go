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
