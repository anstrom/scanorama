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
	updateFieldRole      = "role"
	updateFieldExpiresAt = "expires_at"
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

// shortAPIKeyID matches the abbreviated UUID printed by apikeys list, with or
// without its dots.
var shortAPIKeyID = regexp.MustCompile(`^([[:xdigit:]]{8})(\.{3})?$`)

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
	if !IsSessionRole(generatedKey.KeyInfo.Role) {
		return nil, ErrUnknownRole
	}
	if err := ValidateKeyNotes(generatedKey.KeyInfo.Notes); err != nil {
		return nil, fmt.Errorf("invalid key notes: %w", err)
	}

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
			usage_count, permissions, created_by, notes, role
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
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
		generatedKey.KeyInfo.Role,
	).Scan(&keyInfo.ID, &keyInfo.CreatedAt, &keyInfo.UpdatedAt)

	if err != nil {
		return nil, fmt.Errorf("failed to store API key: %w", err)
	}

	// Copy the rest of the fields
	keyInfo.Name = generatedKey.KeyInfo.Name
	keyInfo.Role = generatedKey.KeyInfo.Role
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
		       created_by, notes, revoked_at, role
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
			&permissionsJSON, &key.CreatedBy, &notes, &key.RevokedAt, &key.Role,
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

// FindAPIKeyByIdentifier finds an API key by UUID, short ID or key prefix, in any
// letter case. The identifier must match exactly one key, active or not.
func (r *APIKeyRepository) FindAPIKeyByIdentifier(identifier string) (*APIKeyInfo, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, fmt.Errorf("API key identifier is required")
	}

	query := `
		SELECT id, name, key_prefix, created_at, updated_at, last_used_at,
		       expires_at, is_active, usage_count, permissions,
		       created_by, notes, revoked_at, role
		FROM api_keys`
	var args []any
	id, err := uuid.Parse(identifier)
	switch short := shortAPIKeyID.FindStringSubmatch(identifier); {
	case err == nil:
		query += " WHERE id = $1"
		args = []any{id.String()}
	case short != nil:
		// Eight hex digits can also be the start of a key prefix.
		query += " WHERE id::text ILIKE $1 || '%' OR key_prefix ILIKE $2 || '%' ORDER BY id"
		args = []any{short[1], db.EscapeLike(identifier)}
	default:
		query += " WHERE key_prefix ILIKE $1 || '%' ORDER BY id"
		args = []any{db.EscapeLike(identifier)}
	}

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query API key: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return uniqueAPIKey(rows, identifier)
}

func uniqueAPIKey(rows *sql.Rows, identifier string) (*APIKeyInfo, error) {
	var key APIKeyInfo
	var permissionsJSON []byte
	var notes sql.NullString
	var matches []string
	for rows.Next() {
		if err := rows.Scan(
			&key.ID, &key.Name, &key.KeyPrefix, &key.CreatedAt, &key.UpdatedAt,
			&key.LastUsedAt, &key.ExpiresAt, &key.IsActive, &key.UsageCount,
			&permissionsJSON, &key.CreatedBy, &notes, &key.RevokedAt, &key.Role,
		); err != nil {
			return nil, fmt.Errorf("failed to scan API key: %w", err)
		}
		match := fmt.Sprintf("%s (%q, prefix %q)", key.ID, key.Name, key.KeyPrefix)
		if status := key.Status(); status != APIKeyStatusActive {
			match += ", " + strings.ToLower(status)
		}
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating API key matches: %w", err)
	}
	switch len(matches) {
	case 0:
		return nil, apiKeyNotFound(identifier)
	case 1:
	default:
		// Without the identifier: it could be a short key that starts another prefix.
		return nil, fmt.Errorf("ambiguous API key identifier. Use one of these full IDs:\n  %s",
			strings.Join(matches, "\n  "))
	}

	key.Notes = notes.String
	if len(permissionsJSON) > 0 {
		if err := json.Unmarshal(permissionsJSON, &key.Permissions); err != nil {
			return nil, fmt.Errorf("failed to unmarshal permissions: %w", err)
		}
	} else {
		key.Permissions = make(map[string]interface{})
	}

	return &key, nil
}

// apiKeyNotFound repeats the identifier only if it cannot be or contain an API
// key: it is shorter than any key or a UUID as the ID column prints it. Without
// its hyphens, a UUID looks like a key made of random hex digits.
func apiKeyNotFound(identifier string) error {
	id, err := uuid.Parse(identifier)
	isID := err == nil && strings.EqualFold(id.String(), identifier)
	if len(identifier) < minAPIKeyLength || isID {
		return apiKeyLookupError(fmt.Sprintf("API key not found: %q", identifier))
	}
	return apiKeyLookupError("API key not found: pass the ID or key prefix that apikeys list prints, not the key")
}

type apiKeyLookupError string

func (e apiKeyLookupError) Error() string { return string(e) }
func (apiKeyLookupError) Unwrap() error   { return sql.ErrNoRows }

// resolveAPIKeyID resolves a prefix once so the write targets only that row.
func (r *APIKeyRepository) resolveAPIKeyID(identifier string) (string, error) {
	identifier = strings.TrimSpace(identifier)
	if id, err := uuid.Parse(identifier); err == nil {
		return id.String(), nil
	}
	key, err := r.FindAPIKeyByIdentifier(identifier)
	if err != nil {
		return "", err
	}
	return key.ID, nil
}

// validateAPIKeyUpdates limits changes to the supported metadata fields.
func validateAPIKeyUpdates(updates map[string]any) error {
	for field, value := range updates {
		switch field {
		case updateFieldName, updateFieldExpiresAt:
		case updateFieldNotes:
			if notes, ok := value.(string); ok {
				if err := ValidateKeyNotes(notes); err != nil {
					return fmt.Errorf("invalid key notes: %w", err)
				}
			}
		case updateFieldRole:
			role, ok := value.(string)
			if !ok || !IsSessionRole(role) {
				return ErrUnknownRole
			}
		default:
			return fmt.Errorf("unsupported update field: %s", field)
		}
	}
	return nil
}

// UpdateAPIKey updates an API key's metadata. If updates has an expiration and
// the key has expired or been revoked, nothing changes and the error is
// ErrAPIKeyEnded.
func (r *APIKeyRepository) UpdateAPIKey(identifier string, updates map[string]interface{}) (*APIKeyInfo, error) {
	if len(updates) == 0 {
		return r.FindAPIKeyByIdentifier(identifier)
	}

	if err := validateAPIKeyUpdates(updates); err != nil {
		return nil, err
	}
	keyID, err := r.resolveAPIKeyID(identifier)
	if err != nil {
		return nil, err
	}
	expiry, setsExpiry := updates[updateFieldExpiresAt]
	notes, setsNotes := updates[updateFieldNotes]
	now := time.Now().UTC()
	// The expiry condition belongs in the UPDATE so a concurrent expiration
	// or revocation cannot turn a dead key back into a valid credential.
	result, err := r.db.Exec(`
		UPDATE api_keys
		SET name = COALESCE($1, name),
		    notes = CASE WHEN $8 THEN $2 ELSE notes END,
		    role = COALESCE($3, role),
		    expires_at = CASE WHEN $4 THEN $5 ELSE expires_at END,
		    updated_at = $6
		WHERE id = $7
		  AND (NOT $4 OR (is_active AND (expires_at IS NULL OR expires_at > $6)))`,
		updates[updateFieldName], notes, updates[updateFieldRole], setsExpiry, expiry, now, keyID, setsNotes)
	if err != nil {
		return nil, fmt.Errorf("failed to update API key: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("failed to get update result: %w", err)
	}

	if rowsAffected == 0 {
		if !setsExpiry {
			return nil, apiKeyNotFound(identifier)
		}
		// With the identifier as given: keyID has hyphens that hide a config key.
		if _, err := r.FindAPIKeyByIdentifier(identifier); err != nil {
			return nil, err
		}
		return nil, ErrAPIKeyEnded
	}

	// Return the updated key
	return r.FindAPIKeyByIdentifier(keyID)
}

// RevokeAPIKey deactivates an API key and records when. A key that is already
// revoked stays as it is, and the error is ErrAPIKeyAlreadyRevoked.
func (r *APIKeyRepository) RevokeAPIKey(identifier string) error {
	keyID, err := r.resolveAPIKeyID(identifier)
	if err != nil {
		return err
	}
	// The condition is part of the statement so that only the first of two
	// concurrent revocations writes.
	query := `
		UPDATE api_keys
		SET is_active = false, revoked_at = $1
		WHERE id = $2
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
		if _, err := r.FindAPIKeyByIdentifier(identifier); err != nil {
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

	if !IsSessionRole(key.info.Role) {
		return nil, ErrInvalidCredentials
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

// activeAPIKeyCondition is shared by new credentials, open sockets, and
// sessions backed by a database key. The first parameter is the current time.
const activeAPIKeyCondition = `k.is_active AND (k.expires_at IS NULL OR k.expires_at > $1)`

// LookupActiveAPIKeyRole returns the current role of a live key by its ID.
func (r *APIKeyRepository) LookupActiveAPIKeyRole(ctx context.Context, id string, now time.Time) (string, error) {
	var role string
	err := r.db.QueryRowContext(ctx, `
		SELECT k.role FROM api_keys k
		WHERE `+activeAPIKeyCondition+` AND k.id = $2`, now, id).Scan(&role)
	if err != nil {
		return "", fmt.Errorf("look up active API key role: %w", err)
	}
	return role, nil
}

// loadActiveKeys reads the keys that are active and not expired. A row that
// fails to scan is skipped rather than aborting validation: one malformed key
// must not lock out every other API client. scanErr is the first such failure.
func (r *APIKeyRepository) loadActiveKeys(ctx context.Context) (keys []storedAPIKey, scanErr, err error) {
	query := `
		SELECT id, name, key_prefix, key_hash, created_at, updated_at,
		       last_used_at, expires_at, is_active, usage_count,
		       permissions, created_by, notes, role
		FROM api_keys k
		WHERE ` + activeAPIKeyCondition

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
			&key.permissions, &key.info.CreatedBy, &notes, &key.info.Role,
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
		logging.Warn("failed to update last_used_at for API key", "key_id", keyID, "error", err)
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
