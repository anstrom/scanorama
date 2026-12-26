// Package auth provides database operations for API key management.
// This file implements CRUD operations for API keys stored in PostgreSQL,
// including creation, validation, updating, and revocation of keys.
package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

const (
	updateFieldName      = "name"
	updateFieldNotes     = "notes"
	updateFieldExpiresAt = "expires_at"
	statsKeyTotalKeys    = "total_keys"
	statsKeyActiveKeys   = "active_keys"
	statsKeyRevokedKeys  = "revoked_keys"
	statsKeyExpiredKeys  = "expired_keys"
	statsKeyUsedKeys     = "used_keys"
)

// ErrAPIKeyAlreadyRevoked means that a key to revoke had been revoked before.
var ErrAPIKeyAlreadyRevoked = errors.New("API key is already revoked")

// ErrAPIKeyEnded means that the expiration of a key was not changed because the
// key had expired or been revoked. Changing it could make the key valid again.
var ErrAPIKeyEnded = errors.New(
	"the expiration of an expired or revoked API key cannot be changed, so nothing was updated;" +
		" create a new key instead")

// generatedKeyPrefix matches the key_prefix CreateDisplayPrefix derives from a
// key made by GenerateAPIKey (lowercase base32).
var generatedKeyPrefix = regexp.MustCompile(`^` + APIKeyPrefix + `_[a-z2-7]{8}\.{3}$`)

// bcryptBodyLength is the length of the encoded salt and digest in a bcrypt hash.
const bcryptBodyLength = 53

// paddingHash is a well-formed bcrypt hash of cost BcryptCost with an all-zero
// salt and digest. No key matches it; comparing with it only takes the time.
var paddingHash = fmt.Sprintf("$2a$%02d$%s", BcryptCost, strings.Repeat(".", bcryptBodyLength))

// APIKeyRepository provides database operations for API keys
type APIKeyRepository struct {
	db *db.DB
	// compare is compareAPIKey, except in tests.
	compare func(apiKey, storedHash string) error
}

// NewAPIKeyRepository creates a new API key repository
func NewAPIKeyRepository(database *db.DB) *APIKeyRepository {
	return &APIKeyRepository{
		db:      database,
		compare: compareAPIKey,
	}
}

// CreateAPIKey stores a new API key in the database
func (r *APIKeyRepository) CreateAPIKey(generatedKey *GeneratedAPIKey) (*APIKeyInfo, error) {
	// Hash the key for secure storage
	keyHash, err := HashAPIKey(generatedKey.Key)
	if err != nil {
		return nil, fmt.Errorf("failed to hash API key: %w", err)
	}

	// Convert permissions to JSONB
	permissionsJSON, err := json.Marshal(generatedKey.KeyInfo.Permissions)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal permissions: %w", err)
	}

	query := `
		INSERT INTO api_keys (
			name, key_hash, key_prefix, expires_at, is_active,
			usage_count, permissions, created_by, notes
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9
		) RETURNING id, created_at, updated_at`

	var keyInfo APIKeyInfo
	err = r.db.QueryRow(query,
		generatedKey.KeyInfo.Name,
		keyHash,
		generatedKey.KeyPrefix,
		generatedKey.KeyInfo.ExpiresAt,
		true, // is_active
		0,    // usage_count
		permissionsJSON,
		generatedKey.KeyInfo.CreatedBy,
		generatedKey.KeyInfo.Notes,
	).Scan(&keyInfo.ID, &keyInfo.CreatedAt, &keyInfo.UpdatedAt)

	if err != nil {
		return nil, fmt.Errorf("failed to store API key: %w", err)
	}

	// Copy the rest of the fields
	keyInfo.Name = generatedKey.KeyInfo.Name
	keyInfo.KeyPrefix = generatedKey.KeyPrefix
	keyInfo.ExpiresAt = generatedKey.KeyInfo.ExpiresAt
	keyInfo.IsActive = true
	keyInfo.UsageCount = 0
	keyInfo.Permissions = generatedKey.KeyInfo.Permissions
	keyInfo.CreatedBy = generatedKey.KeyInfo.CreatedBy
	keyInfo.Notes = generatedKey.KeyInfo.Notes

	return &keyInfo, nil
}

// ListAPIKeys retrieves the active API keys, the expired ones if showExpired is
// set, and the revoked or otherwise inactive ones if showInactive is set.
func (r *APIKeyRepository) ListAPIKeys(showExpired, showInactive bool) ([]APIKeyInfo, error) {
	query := `
		SELECT id, name, key_prefix, created_at, updated_at, last_used_at,
		       expires_at, is_active, usage_count, permissions,
		       created_by, notes, revoked_at
		FROM api_keys
		ORDER BY created_at DESC`

	rows, err := r.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to query API keys: %w", err)
	}
	defer func() { _ = rows.Close() }()

	keys := make([]APIKeyInfo, 0)
	for rows.Next() {
		var key APIKeyInfo
		var permissionsJSON []byte
		var notes sql.NullString

		err := rows.Scan(
			&key.ID, &key.Name, &key.KeyPrefix, &key.CreatedAt, &key.UpdatedAt,
			&key.LastUsedAt, &key.ExpiresAt, &key.IsActive, &key.UsageCount,
			&permissionsJSON, &key.CreatedBy, &notes, &key.RevokedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan API key row: %w", err)
		}

		// Filtered here so that the flags and the displayed status cannot differ.
		switch key.Status() {
		case APIKeyStatusExpired:
			if !showExpired {
				continue
			}
		case APIKeyStatusRevoked, APIKeyStatusInactive:
			if !showInactive {
				continue
			}
		}
		key.Notes = notes.String

		// Unmarshal permissions
		if len(permissionsJSON) > 0 {
			if err := json.Unmarshal(permissionsJSON, &key.Permissions); err != nil {
				return nil, fmt.Errorf("failed to unmarshal permissions: %w", err)
			}
		} else {
			key.Permissions = make(map[string]interface{})
		}

		keys = append(keys, key)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating API key rows: %w", err)
	}

	return keys, nil
}

// FindAPIKeyByIdentifier finds an API key by ID or prefix
func (r *APIKeyRepository) FindAPIKeyByIdentifier(identifier string) (*APIKeyInfo, error) {
	var query string
	var args []interface{}

	// Try to parse as UUID first, if it fails, search by prefix
	_, err := uuid.Parse(identifier)
	if err == nil {
		// Valid UUID - search by ID only
		query = `
			SELECT id, name, key_prefix, created_at, updated_at, last_used_at,
			       expires_at, is_active, usage_count, permissions,
			       created_by, notes, revoked_at
			FROM api_keys
			WHERE id = $1
			LIMIT 1`
		args = []interface{}{identifier}
	} else {
		// Not a valid UUID - search by prefix
		query = `
			SELECT id, name, key_prefix, created_at, updated_at, last_used_at,
			       expires_at, is_active, usage_count, permissions,
			       created_by, notes, revoked_at
			FROM api_keys
			WHERE key_prefix LIKE $1 || '%'
			LIMIT 1`
		args = []interface{}{db.EscapeLike(identifier)}
	}

	var key APIKeyInfo
	var permissionsJSON []byte
	var notes sql.NullString

	err = r.db.QueryRow(query, args...).Scan(
		&key.ID, &key.Name, &key.KeyPrefix, &key.CreatedAt, &key.UpdatedAt,
		&key.LastUsedAt, &key.ExpiresAt, &key.IsActive, &key.UsageCount,
		&permissionsJSON, &key.CreatedBy, &notes, &key.RevokedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("API key not found: %s", identifier)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query API key: %w", err)
	}
	key.Notes = notes.String

	// Unmarshal permissions
	if len(permissionsJSON) > 0 {
		if err := json.Unmarshal(permissionsJSON, &key.Permissions); err != nil {
			return nil, fmt.Errorf("failed to unmarshal permissions: %w", err)
		}
	} else {
		key.Permissions = make(map[string]interface{})
	}

	return &key, nil
}

// UpdateAPIKey updates an API key's metadata. If updates has an expiration and
// the key has expired or been revoked, nothing changes and the error is
// ErrAPIKeyEnded.
func (r *APIKeyRepository) UpdateAPIKey(keyID string, updates map[string]interface{}) (*APIKeyInfo, error) {
	if len(updates) == 0 {
		return r.FindAPIKeyByIdentifier(keyID)
	}

	// Build dynamic update query
	setParts := []string{}
	args := []interface{}{}
	argIndex := 1

	for field, value := range updates {
		switch field {
		case updateFieldName:
			setParts = append(setParts, fmt.Sprintf("name = $%d", argIndex))
			args = append(args, value)
			argIndex++
		case updateFieldNotes:
			setParts = append(setParts, fmt.Sprintf("notes = $%d", argIndex))
			args = append(args, value)
			argIndex++
		case updateFieldExpiresAt:
			setParts = append(setParts, fmt.Sprintf("expires_at = $%d", argIndex))
			args = append(args, value)
			argIndex++
		default:
			return nil, fmt.Errorf("unsupported update field: %s", field)
		}
	}

	// Always update the updated_at timestamp
	setParts = append(setParts, fmt.Sprintf("updated_at = $%d", argIndex))
	args = append(args, time.Now().UTC())
	argIndex++

	// Add WHERE clause
	args = append(args, keyID)
	condition := fmt.Sprintf("(id = $%d OR key_prefix LIKE $%d || '%%')", argIndex, argIndex)
	_, setsExpiry := updates[updateFieldExpiresAt]
	if setsExpiry {
		// Part of the statement, so that a key that ends after the caller looked
		// it up is refused too. The clock is that of ValidateAPIKey.
		argIndex++
		args = append(args, time.Now().UTC())
		condition += fmt.Sprintf(" AND is_active AND (expires_at IS NULL OR expires_at > $%d)", argIndex)
	}

	// SET columns come from the whitelisted update fields above; every value is bound as $N.
	query := fmt.Sprintf( // nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		`
		UPDATE api_keys
		SET %s
		WHERE %s`,
		strings.Join(setParts, ", "), condition)

	result, err := r.db.Exec(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to update API key: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("failed to get update result: %w", err)
	}

	if rowsAffected == 0 {
		if !setsExpiry {
			return nil, fmt.Errorf("API key not found: %s", keyID)
		}
		if _, err := r.FindAPIKeyByIdentifier(keyID); err != nil {
			return nil, err
		}
		return nil, ErrAPIKeyEnded
	}

	// Return the updated key
	return r.FindAPIKeyByIdentifier(keyID)
}

// RevokeAPIKey deactivates an API key and records when. A key that is already
// revoked stays as it is, and the error is ErrAPIKeyAlreadyRevoked.
func (r *APIKeyRepository) RevokeAPIKey(keyID string) error {
	// The condition is part of the statement so that only the first of two
	// concurrent revocations writes.
	query := `
		UPDATE api_keys
		SET is_active = false, revoked_at = $1
		WHERE (id = $2 OR key_prefix LIKE $2 || '%')
		AND revoked_at IS NULL`

	result, err := r.db.Exec(query, time.Now().UTC(), keyID)
	if err != nil {
		return fmt.Errorf("failed to revoke API key: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get revoke result: %w", err)
	}

	if rowsAffected == 0 {
		if _, err := r.FindAPIKeyByIdentifier(keyID); err != nil {
			return err
		}
		return ErrAPIKeyAlreadyRevoked
	}

	return nil
}

// storedAPIKey is an api_keys row as read for validation.
type storedAPIKey struct {
	info        APIKeyInfo
	hash        string
	permissions []byte
}

// hasGeneratedForm reports whether the row has the prefix and hash cost that
// CreateAPIKey writes, so that its key can be found by prefix. Rows written
// another way may have a prefix that does not follow from their key.
func (k *storedAPIKey) hasGeneratedForm() bool {
	cost, err := bcrypt.Cost([]byte(k.hash))
	return err == nil && cost == BcryptCost && generatedKeyPrefix.MatchString(k.info.KeyPrefix)
}

// ValidateAPIKey checks if an API key is valid for authentication. It returns
// ErrInvalidCredentials when no active key matches; any other error, such as
// that of an ended ctx, means the key could not be checked.
func (r *APIKeyRepository) ValidateAPIKey(ctx context.Context, apiKey string) (*APIKeyInfo, error) {
	if !IsValidAPIKeyFormat(apiKey) {
		return nil, fmt.Errorf("invalid API key format: %w", ErrInvalidCredentials)
	}

	// The rows are closed before the first comparison: bcrypt is slow, and the
	// connection must not stay checked out for it.
	keys, scanErr, err := r.loadActiveKeys(ctx)
	if err != nil {
		return nil, err
	}

	key, err := r.matchKey(ctx, apiKey, keys)
	if err != nil {
		return nil, err
	}
	if key == nil {
		// If rows were skipped, the key may have been one of them, so report
		// the scan failure instead of a plain mismatch.
		if scanErr != nil {
			return nil, fmt.Errorf("failed to scan API key for validation: %w", scanErr)
		}
		return nil, fmt.Errorf("invalid API key: %w", ErrInvalidCredentials)
	}

	if len(key.permissions) > 0 {
		if err := json.Unmarshal(key.permissions, &key.info.Permissions); err != nil {
			return nil, fmt.Errorf("failed to unmarshal permissions: %w", err)
		}
	} else {
		key.info.Permissions = make(map[string]interface{})
	}

	// Update last used timestamp asynchronously to avoid slowing down auth. The
	// key was used even if the client leaves now, so this does not end with ctx.
	go r.updateLastUsed(key.info.ID)

	return &key.info, nil
}

// loadActiveKeys reads the keys that are active and not expired. A row that
// fails to scan is skipped rather than aborting validation: one malformed key
// must not lock out every other API client. scanErr is the first such failure.
func (r *APIKeyRepository) loadActiveKeys(ctx context.Context) (keys []storedAPIKey, scanErr, err error) {
	query := `
		SELECT id, name, key_prefix, key_hash, created_at, updated_at,
		       last_used_at, expires_at, is_active, usage_count,
		       permissions, created_by, notes
		FROM api_keys
		WHERE is_active = true
		AND (expires_at IS NULL OR expires_at > $1)`

	rows, err := r.db.QueryContext(ctx, query, time.Now().UTC())
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query API keys for validation: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var key storedAPIKey
		var notes sql.NullString

		err := rows.Scan(
			&key.info.ID, &key.info.Name, &key.info.KeyPrefix, &key.hash,
			&key.info.CreatedAt, &key.info.UpdatedAt, &key.info.LastUsedAt,
			&key.info.ExpiresAt, &key.info.IsActive, &key.info.UsageCount,
			&key.permissions, &key.info.CreatedBy, &notes,
		)
		if err != nil {
			logging.Warn("skipping API key row that failed to scan during validation", "error", err)
			if scanErr == nil {
				scanErr = err
			}
			continue
		}
		key.info.Notes = notes.String
		keys = append(keys, key)
	}

	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("error during API key validation: %w", err)
	}
	return keys, scanErr, nil
}

// matchKey returns the entry of keys that apiKey belongs to, or nil if there is
// none. It compares apiKey with the keys that share its prefix and with those
// whose prefix cannot be relied on (see hasGeneratedForm).
//
// Every lookup without a match performs the same number of comparisons: those
// with a shared prefix are padded to the size of the largest group of keys with
// one prefix.
func (r *APIKeyRepository) matchKey(
	ctx context.Context, apiKey string, keys []storedAPIKey,
) (*storedAPIKey, error) {
	prefix := CreateDisplayPrefix(apiKey)
	var samePrefix, anyPrefix []*storedAPIKey
	groupSizes := make(map[string]int)
	padding := 0
	for i := range keys {
		key := &keys[i]
		if !key.hasGeneratedForm() {
			anyPrefix = append(anyPrefix, key)
			continue
		}
		groupSizes[key.info.KeyPrefix]++
		padding = max(padding, groupSizes[key.info.KeyPrefix])
		if key.info.KeyPrefix == prefix {
			samePrefix = append(samePrefix, key)
		}
	}

	for _, key := range samePrefix {
		err := r.compareKey(ctx, apiKey, key.hash)
		if err == nil {
			return key, nil
		}
		// A malformed hash fails without a comparison and keeps its padding.
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			padding--
		}
	}
	for _, key := range anyPrefix {
		if r.compareKey(ctx, apiKey, key.hash) == nil {
			return key, nil
		}
	}
	for range padding {
		_ = r.compareKey(ctx, apiKey, paddingHash)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("API key validation stopped: %w", err)
	}
	return nil, nil
}

// compareKey compares apiKey with hash unless ctx has ended.
func (r *APIKeyRepository) compareKey(ctx context.Context, apiKey, hash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.compare(apiKey, hash)
}

// updateLastUsed updates the last_used_at timestamp and usage count
func (r *APIKeyRepository) updateLastUsed(keyID string) {
	query := `
		UPDATE api_keys
		SET last_used_at = $1, usage_count = usage_count + 1, updated_at = $1
		WHERE id = $2`

	_, err := r.db.Exec(query, time.Now().UTC(), keyID)
	if err != nil {
		// Log error but don't fail the authentication
		// In production, you might want to use a proper logger here
		fmt.Printf("Warning: Failed to update last_used_at for API key %s: %v\n", keyID, err)
	}
}

// CleanupExpiredKeys deactivates expired API keys. It stops when ctx ends.
func (r *APIKeyRepository) CleanupExpiredKeys(ctx context.Context) (int, error) {
	query := `
		UPDATE api_keys
		SET is_active = false, updated_at = $1
		WHERE is_active = true
		AND expires_at IS NOT NULL
		AND expires_at < $1`

	result, err := r.db.ExecContext(ctx, query, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("failed to cleanup expired API keys: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to get cleanup result: %w", err)
	}

	return int(rowsAffected), nil
}
