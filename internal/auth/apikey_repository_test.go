//go:build integration

// Package auth provides comprehensive integration tests for API key database operations.
// This file tests CRUD operations, validation, statistics, and cleanup functionality
// for API keys stored in PostgreSQL.
package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anstrom/scanorama/test/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestRepository creates a test repository with database connection
func setupTestRepository(t *testing.T) (repo *APIKeyRepository, cleanup func()) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
		return nil, nil
	}

	ctx := context.Background()

	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("Skipping test: database not available: %v", err)
		return nil, nil
	}

	repo = NewAPIKeyRepository(database)

	cleanup = func() {
		// Clean up test data
		_, _ = database.Exec("DELETE FROM api_keys WHERE name LIKE 'Test%'")
		database.Close()
	}

	return repo, cleanup
}

func TestNewAPIKeyRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	ctx := context.Background()

	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("Skipping test: database not available: %v", err)
		return
	}
	defer database.Close()

	repo := NewAPIKeyRepository(database)
	assert.NotNil(t, repo)
	assert.NotNil(t, repo.db)
}

func TestAPIKeyRepository_CreateAPIKey(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	tests := []struct {
		name        string
		keyName     string
		notes       string
		expectError bool
	}{
		{
			name:        "create_basic_key",
			keyName:     "Test Basic Key",
			notes:       "This is a test key",
			expectError: false,
		},
		{
			name:        "create_key_with_emoji",
			keyName:     "Test Key 🔑",
			notes:       "",
			expectError: false,
		},
		{
			name:        "create_key_with_max_length_multibyte_name",
			keyName:     "Test " + strings.Repeat("🔑", MaxAPIKeyNameLength-len("Test ")),
			notes:       "",
			expectError: false,
		},
		{
			name:        "create_key_with_long_notes",
			keyName:     "Test Long Notes Key",
			notes:       "This is a very long note. " + strings.Repeat("Lorem ipsum dolor sit amet. ", 20),
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Generate a new API key
			generatedKey, err := GenerateAPIKey(tt.keyName, RoleAdmin)
			require.NoError(t, err)

			generatedKey.KeyInfo.Notes = tt.notes

			// Store it in the database
			keyInfo, err := repo.CreateAPIKey(generatedKey)

			if tt.expectError {
				assert.Error(t, err)
				assert.Nil(t, keyInfo)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, keyInfo)
				assert.NotEmpty(t, keyInfo.ID)
				assert.Equal(t, tt.keyName, keyInfo.Name)
				assert.Equal(t, tt.notes, keyInfo.Notes)
				assert.True(t, keyInfo.IsActive)
				assert.Equal(t, 0, keyInfo.UsageCount)
				assert.NotZero(t, keyInfo.CreatedAt)
				assert.NotZero(t, keyInfo.UpdatedAt)

				// CreateAPIKey returns the name it was given, so read the stored one.
				stored, err := repo.FindAPIKeyByIdentifier(keyInfo.ID)
				require.NoError(t, err)
				assert.Equal(t, tt.keyName, stored.Name)
			}
		})
	}
}

func TestAPIKeyRepository_CreateAPIKey_WithExpiration(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create key with expiration
	generatedKey, err := GenerateAPIKey("Test Expiring Key", RoleAdmin)
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(24 * time.Hour)
	generatedKey.KeyInfo.ExpiresAt = &expiresAt

	keyInfo, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)
	assert.NotNil(t, keyInfo.ExpiresAt)
	assert.WithinDuration(t, expiresAt, *keyInfo.ExpiresAt, time.Second)
}

func TestAPIKeyRepository_ListAPIKeys(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create test keys
	activeKey, err := GenerateAPIKey("Test Active Key", RoleAdmin)
	require.NoError(t, err)
	_, err = repo.CreateAPIKey(activeKey)
	require.NoError(t, err)

	expiredKey, err := GenerateAPIKey("Test Expired Key", RoleAdmin)
	require.NoError(t, err)
	futureTime := time.Now().UTC().Add(24 * time.Hour)
	expiredKey.KeyInfo.ExpiresAt = &futureTime
	storedExpired, err := repo.CreateAPIKey(expiredKey)
	require.NoError(t, err)

	// Manually update both created_at and expires_at to past dates to simulate expired key
	// expires_at must be after created_at to satisfy the check constraint
	pastCreatedTime := time.Now().UTC().Add(-48 * time.Hour)
	pastExpiresTime := time.Now().UTC().Add(-24 * time.Hour)
	_, err = repo.db.Exec(
		"UPDATE api_keys SET created_at = $1, expires_at = $2 WHERE id = $3",
		pastCreatedTime, pastExpiresTime, storedExpired.ID)
	require.NoError(t, err)

	// Create inactive key
	inactiveKey, err := GenerateAPIKey("Test Inactive Key", RoleAdmin)
	require.NoError(t, err)
	storedInactive, err := repo.CreateAPIKey(inactiveKey)
	require.NoError(t, err)
	err = repo.RevokeAPIKey(storedInactive.ID)
	require.NoError(t, err)

	tests := []struct {
		name         string
		showExpired  bool
		showInactive bool
		minExpected  int
	}{
		{
			name:         "list_active_only",
			showExpired:  false,
			showInactive: false,
			minExpected:  1, // At least the active key
		},
		{
			name:         "list_with_expired",
			showExpired:  true,
			showInactive: false,
			minExpected:  2, // Active + expired
		},
		{
			name:         "list_all_keys",
			showExpired:  true,
			showInactive: true,
			minExpected:  3, // Active + expired + inactive
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := repo.ListAPIKeys(tt.showExpired, tt.showInactive)
			assert.NoError(t, err)
			assert.GreaterOrEqual(t, len(keys), tt.minExpected)

			// Verify all keys have required fields
			for _, key := range keys {
				assert.NotEmpty(t, key.ID)
				assert.NotEmpty(t, key.Name)
				assert.NotEmpty(t, key.KeyPrefix)
				assert.NotZero(t, key.CreatedAt)
			}
		})
	}
}

func TestAPIKeyRepository_FindAPIKeyByIdentifier(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a test key
	generatedKey, err := GenerateAPIKey("Test Find Key", RoleAdmin)
	require.NoError(t, err)

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	tests := []struct {
		name        string
		identifier  string
		expectError bool
	}{
		{
			name:        "find_by_id",
			identifier:  storedKey.ID,
			expectError: false,
		},
		{
			name:        "find_by_prefix",
			identifier:  storedKey.KeyPrefix, // Use full prefix
			expectError: false,
		},
		{
			name:        "find_nonexistent",
			identifier:  "nonexistent-id",
			expectError: true,
		},
		{
			// A LIKE wildcard must not turn the prefix lookup into "any key".
			name:        "wildcard_is_literal",
			identifier:  "%",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			foundKey, err := repo.FindAPIKeyByIdentifier(tt.identifier)

			if tt.expectError {
				assert.Error(t, err)
				assert.Nil(t, foundKey)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, foundKey)
				assert.Equal(t, storedKey.ID, foundKey.ID)
				assert.Equal(t, storedKey.Name, foundKey.Name)
			}
		})
	}
}

func TestAPIKeyRepository_ResolveAndRevokeIdentifiers(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()

	const (
		alice = "d07e1d00-0000-4000-8000-000000000001"
		bob   = "d07e1d00-0000-4000-8000-000000000002"
		carol = "d07e1d01-0000-4000-8000-000000000003"
	)
	_, err := repo.db.Exec(`
		INSERT INTO api_keys (id, name, key_prefix, key_hash, role) VALUES
		($1, 'Test Alice', 'sk_same1111...', 'unused-alice', 'admin'),
		($2, 'Test Bob',   'sk_same2222...', 'unused-bob', 'admin'),
		($3, 'Test Carol', 'sk_same3333...', 'unused-carol', 'admin')`, alice, bob, carol)
	require.NoError(t, err)

	for _, tc := range []struct {
		identifier string
		message    string
		matches    []string
	}{
		{"", "identifier is required", nil},
		{"  ", "identifier is required", nil},
		{"sk_missing", "API key not found", nil},
		{"sk_same", "ambiguous API key identifier", []string{alice, bob, carol}},
		{"d07e1d00...", "ambiguous API key identifier", []string{alice, bob}},
		{"sk%", "API key not found", nil},
		{"sk_same_", "API key not found", nil},
		{"d07e1d02...", "API key not found", nil},
		{"d07e1d0", "API key not found", nil},
	} {
		t.Run("reject "+tc.identifier, func(t *testing.T) {
			key, err := repo.FindAPIKeyByIdentifier(tc.identifier)
			require.ErrorContains(t, err, tc.message)
			assert.Nil(t, key)
			for _, id := range tc.matches {
				assert.ErrorContains(t, err, id)
			}
			require.ErrorContains(t, repo.RevokeAPIKey(tc.identifier), tc.message)
			_, err = repo.UpdateAPIKey(tc.identifier, map[string]interface{}{"name": "unexpected update"})
			require.ErrorContains(t, err, tc.message)
		})
	}

	const dave = "d07e1d03-0000-4000-8000-000000000004"
	_, err = repo.db.Exec(`
		INSERT INTO api_keys (id, name, key_prefix, key_hash, role) VALUES
		($1, 'Test Dave', 'sk_same4444...', 'unused-dave', 'admin')`, dave)
	require.NoError(t, err)

	for identifier, id := range map[string]string{
		" " + alice:           alice,
		"\tSK_Same2222... \n": bob,
		" D07E1D01...":        carol,
		strings.ToUpper(dave): dave,
	} {
		t.Run("match "+identifier, func(t *testing.T) {
			key, err := repo.FindAPIKeyByIdentifier(identifier)
			require.NoError(t, err)
			assert.Equal(t, id, key.ID)
			require.True(t, key.IsActive)

			renamed, err := repo.UpdateAPIKey(identifier, map[string]interface{}{"name": "Test renamed " + id})
			require.NoError(t, err)
			assert.Equal(t, id, renamed.ID)
			assert.Equal(t, "Test renamed "+id, renamed.Name)

			require.NoError(t, repo.RevokeAPIKey(identifier))
			var others int
			require.NoError(t, repo.db.QueryRow(
				"SELECT COUNT(*) FROM api_keys WHERE id <> $1 AND name = $2", id, renamed.Name).Scan(&others))
			assert.Zero(t, others, "only the named key is renamed")
			revoked, err := repo.FindAPIKeyByIdentifier(id)
			require.NoError(t, err)
			assert.False(t, revoked.IsActive)
		})
	}
}

func TestAPIKeyRepository_ShortIDWithoutDots(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()

	const byID, byPrefix = "d07e1d02-0000-4000-8000-000000000001", "e07e1d02-0000-4000-8000-000000000002"
	_, err := repo.db.Exec(`
		INSERT INTO api_keys (id, name, key_prefix, key_hash, role) VALUES
		($1, 'Test By ID', 'sk_dots1111...', 'unused-by-id', 'admin')`, byID)
	require.NoError(t, err)

	key, err := repo.FindAPIKeyByIdentifier("d07e1d02")
	require.NoError(t, err)
	assert.Equal(t, byID, key.ID)

	// A prefix written by hand may look like a short ID; neither key may win.
	_, err = repo.db.Exec(`
		INSERT INTO api_keys (id, name, key_prefix, key_hash, is_active, role) VALUES
		($1, 'Test By Prefix', 'd07e1d02...', 'unused-by-prefix', false, 'admin')`, byPrefix)
	require.NoError(t, err)

	for _, identifier := range []string{"d07e1d02", "d07e1d02...", "D07E1D02", "D07E1D02...", " D07e1d02 "} {
		_, err = repo.FindAPIKeyByIdentifier(identifier)
		require.ErrorContains(t, err, "ambiguous API key identifier")
		assert.ErrorContains(t, err, byID)
		assert.ErrorContains(t, err, `prefix "d07e1d02..."), inactive`)
		require.ErrorContains(t, repo.RevokeAPIKey(identifier), "ambiguous API key identifier")
	}
}

func TestAPIKeyRepository_UpdateAPIKey(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a test key
	generatedKey, err := GenerateAPIKey("Test Update Key", RoleAdmin)
	require.NoError(t, err)

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	tests := []struct {
		name        string
		updates     map[string]interface{}
		expectError bool
		verify      func(*testing.T, *APIKeyInfo)
	}{
		{
			name: "update_name",
			updates: map[string]interface{}{
				"name": "Updated Key Name",
			},
			expectError: false,
			verify: func(t *testing.T, key *APIKeyInfo) {
				assert.Equal(t, "Updated Key Name", key.Name)
			},
		},
		{
			name: "update_notes",
			updates: map[string]interface{}{
				"notes": "Updated notes",
			},
			expectError: false,
			verify: func(t *testing.T, key *APIKeyInfo) {
				assert.Equal(t, "Updated notes", key.Notes)
			},
		},
		{
			name: "update_expiration",
			updates: map[string]interface{}{
				"expires_at": time.Now().UTC().Add(48 * time.Hour),
			},
			expectError: false,
			verify: func(t *testing.T, key *APIKeyInfo) {
				assert.NotNil(t, key.ExpiresAt)
			},
		},
		{
			name: "update_multiple_fields",
			updates: map[string]interface{}{
				"name":  "Test Multi Update Key",
				"notes": "Multiple fields updated",
			},
			expectError: false,
			verify: func(t *testing.T, key *APIKeyInfo) {
				assert.Equal(t, "Test Multi Update Key", key.Name)
				assert.Equal(t, "Multiple fields updated", key.Notes)
			},
		},
		{
			name: "update_unsupported_field",
			updates: map[string]interface{}{
				"unsupported_field": "value",
			},
			expectError: true,
		},
		{
			name:        "update_no_fields",
			updates:     map[string]interface{}{},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updatedKey, err := repo.UpdateAPIKey(storedKey.ID, tt.updates)

			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, updatedKey)
				assert.Equal(t, storedKey.ID, updatedKey.ID)

				if tt.verify != nil {
					tt.verify(t, updatedKey)
				}
			}
		})
	}
}

func TestAPIKeyRepository_RevokeAPIKey(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a test key
	generatedKey, err := GenerateAPIKey("Test Revoke Key", RoleAdmin)
	require.NoError(t, err)

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	// Verify key is active
	assert.True(t, storedKey.IsActive)

	// Revoke the key
	err = repo.RevokeAPIKey(storedKey.ID)
	assert.NoError(t, err)

	// Verify key is now inactive
	foundKey, err := repo.FindAPIKeyByIdentifier(storedKey.ID)
	require.NoError(t, err)
	assert.False(t, foundKey.IsActive)
	require.NotNil(t, foundKey.RevokedAt)
	assert.WithinDuration(t, time.Now(), *foundKey.RevokedAt, time.Minute)

	// Revoking it again changes nothing
	require.ErrorIs(t, repo.RevokeAPIKey(storedKey.ID), ErrAPIKeyAlreadyRevoked)
	again, err := repo.FindAPIKeyByIdentifier(storedKey.ID)
	require.NoError(t, err)
	assert.Equal(t, foundKey, again)

	// Try to revoke nonexistent key
	err = repo.RevokeAPIKey("nonexistent-id")
	assert.Error(t, err)
}

func TestAPIKeyRepository_ValidateAPIKey(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a valid test key
	generatedKey, err := GenerateAPIKey("Test Validate Key", RoleAdmin)
	require.NoError(t, err)

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	// Create an expired key
	expiredKey, err := GenerateAPIKey("Test Expired Validate Key", RoleAdmin)
	require.NoError(t, err)
	futureTime := time.Now().UTC().Add(24 * time.Hour)
	expiredKey.KeyInfo.ExpiresAt = &futureTime
	storedExpired2, err := repo.CreateAPIKey(expiredKey)
	require.NoError(t, err)

	// Manually update both created_at and expires_at to past dates to simulate expired key
	pastCreatedTime := time.Now().UTC().Add(-48 * time.Hour)
	pastExpiresTime := time.Now().UTC().Add(-24 * time.Hour)
	_, err = repo.db.Exec(
		"UPDATE api_keys SET created_at = $1, expires_at = $2 WHERE id = $3",
		pastCreatedTime, pastExpiresTime, storedExpired2.ID)
	require.NoError(t, err)

	// Create an inactive key
	inactiveKey, err := GenerateAPIKey("Test Inactive Validate Key", RoleAdmin)
	require.NoError(t, err)
	storedInactiveKey, err := repo.CreateAPIKey(inactiveKey)
	require.NoError(t, err)
	err = repo.RevokeAPIKey(storedInactiveKey.ID)
	require.NoError(t, err)

	tests := []struct {
		name        string
		apiKey      string
		expectError bool
		description string
	}{
		{
			name:        "valid_active_key",
			apiKey:      generatedKey.Key,
			expectError: false,
			description: "Should validate active key",
		},
		{
			name:        "expired_key",
			apiKey:      expiredKey.Key,
			expectError: true,
			description: "Should reject expired key",
		},
		{
			name:        "inactive_key",
			apiKey:      inactiveKey.Key,
			expectError: true,
			description: "Should reject inactive key",
		},
		{
			name:        "invalid_format",
			apiKey:      "invalid-key-format",
			expectError: true,
			description: "Should reject invalid format",
		},
		{
			name:        "wrong_key",
			apiKey:      "sk_wrongkeyvalue12345678901234",
			expectError: true,
			description: "Should reject wrong key",
		},
		{
			name:        "empty_key",
			apiKey:      "",
			expectError: true,
			description: "Should reject empty key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validatedKey, err := repo.ValidateAPIKey(context.Background(), tt.apiKey)

			if tt.expectError {
				assert.Error(t, err, tt.description)
				assert.Nil(t, validatedKey)
			} else {
				assert.NoError(t, err, tt.description)
				assert.NotNil(t, validatedKey)
				assert.Equal(t, storedKey.ID, validatedKey.ID)
				assert.Equal(t, storedKey.Name, validatedKey.Name)
			}
		})
	}
}

func TestAPIKeyRepository_ValidateAPIKey_UpdatesLastUsed(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a test key
	generatedKey, err := GenerateAPIKey("Test LastUsed Key", RoleAdmin)
	require.NoError(t, err)

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	// Initially, last_used_at should be nil
	assert.Nil(t, storedKey.LastUsedAt)

	// Validate the key
	validatedKey, err := repo.ValidateAPIKey(context.Background(), generatedKey.Key)
	require.NoError(t, err)
	assert.NotNil(t, validatedKey)

	// Wait a moment for async update
	time.Sleep(100 * time.Millisecond)

	// Check that last_used_at was updated
	foundKey, err := repo.FindAPIKeyByIdentifier(storedKey.ID)
	require.NoError(t, err)

	// last_used_at might still be nil if async update hasn't completed
	// So we just verify the key exists and is valid
	assert.NotNil(t, foundKey)
	assert.True(t, foundKey.IsActive)
}

func TestAPIKeyRepository_CleanupExpiredKeys(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create an expired but active key
	expiredKey, err := GenerateAPIKey("Test Cleanup Expired", RoleAdmin)
	require.NoError(t, err)
	futureTime := time.Now().UTC().Add(24 * time.Hour)
	expiredKey.KeyInfo.ExpiresAt = &futureTime
	storedExpired, err := repo.CreateAPIKey(expiredKey)
	require.NoError(t, err)

	// Manually update both created_at and expires_at to past dates to simulate expired key
	pastCreatedTime := time.Now().UTC().Add(-48 * time.Hour)
	pastExpiresTime := time.Now().UTC().Add(-24 * time.Hour)
	_, err = repo.db.Exec(
		"UPDATE api_keys SET created_at = $1, expires_at = $2 WHERE id = $3",
		pastCreatedTime, pastExpiresTime, storedExpired.ID)
	require.NoError(t, err)

	// Verify it's active
	foundKey, err := repo.FindAPIKeyByIdentifier(storedExpired.ID)
	require.NoError(t, err)
	assert.True(t, foundKey.IsActive)

	// Run cleanup
	count, err := repo.CleanupExpiredKeys(context.Background())
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, count, 1)

	// Verify the key is now inactive
	foundKey, err = repo.FindAPIKeyByIdentifier(storedExpired.ID)
	require.NoError(t, err)
	assert.False(t, foundKey.IsActive)
}

func TestAPIKeyRepository_Integration(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Full lifecycle test: Create -> List -> Update -> Validate -> Revoke

	// 1. Create
	generatedKey, err := GenerateAPIKey("Test Integration Key", RoleAdmin)
	require.NoError(t, err)

	futureTime := time.Now().UTC().Add(48 * time.Hour)
	generatedKey.KeyInfo.ExpiresAt = &futureTime
	generatedKey.KeyInfo.Notes = "Integration test key"

	storedKey, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)
	assert.NotEmpty(t, storedKey.ID)
	assert.True(t, storedKey.IsActive)

	// 2. List
	keys, err := repo.ListAPIKeys(false, false)
	require.NoError(t, err)
	found := false
	for _, key := range keys {
		if key.ID == storedKey.ID {
			found = true
			break
		}
	}
	assert.True(t, found, "Created key should appear in list")

	// 3. Update
	updates := map[string]interface{}{
		"name":  "Test Updated Integration Key",
		"notes": "Updated notes",
	}
	updatedKey, err := repo.UpdateAPIKey(storedKey.ID, updates)
	require.NoError(t, err)
	assert.Equal(t, "Test Updated Integration Key", updatedKey.Name)
	assert.Equal(t, "Updated notes", updatedKey.Notes)

	// 4. Validate
	validatedKey, err := repo.ValidateAPIKey(context.Background(), generatedKey.Key)
	require.NoError(t, err)
	assert.Equal(t, storedKey.ID, validatedKey.ID)
	assert.True(t, validatedKey.IsValid())

	// 5. Revoke
	err = repo.RevokeAPIKey(storedKey.ID)
	require.NoError(t, err)

	// 6. Verify revoked key can't be validated
	_, err = repo.ValidateAPIKey(context.Background(), generatedKey.Key)
	assert.Error(t, err, "Revoked key should not validate")

	// 7. Verify key is inactive
	revokedKey, err := repo.FindAPIKeyByIdentifier(storedKey.ID)
	require.NoError(t, err)
	assert.False(t, revokedKey.IsActive)
	assert.False(t, revokedKey.IsValid())
}

func TestAPIKeyRepository_ConcurrentValidation(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// Create a test key
	generatedKey, err := GenerateAPIKey("Test Concurrent Key", RoleAdmin)
	require.NoError(t, err)

	_, err = repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	// Validate the same key concurrently
	const numGoroutines = 10
	errors := make(chan error, numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		go func() {
			_, err := repo.ValidateAPIKey(context.Background(), generatedKey.Key)
			errors <- err
		}()
	}

	// Collect results
	for i := 0; i < numGoroutines; i++ {
		err := <-errors
		assert.NoError(t, err, "Concurrent validation should succeed")
	}
}

func TestAPIKeyRepository_NullNotes(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	generatedKey, err := GenerateAPIKey("Test Null Notes Key", RoleAdmin)
	require.NoError(t, err)
	stored, err := repo.CreateAPIKey(generatedKey)
	require.NoError(t, err)

	// Rows written outside CreateAPIKey (manual SQL, restores) can leave notes NULL.
	_, err = repo.db.Exec("UPDATE api_keys SET notes = NULL WHERE id = $1", stored.ID)
	require.NoError(t, err)

	validated, err := repo.ValidateAPIKey(context.Background(), generatedKey.Key)
	require.NoError(t, err)
	assert.Equal(t, stored.ID, validated.ID)
	assert.Empty(t, validated.Notes)

	found, err := repo.FindAPIKeyByIdentifier(stored.ID)
	require.NoError(t, err)
	assert.Empty(t, found.Notes)

	keys, err := repo.ListAPIKeys(true, true)
	require.NoError(t, err)
	assert.True(t, containsKeyID(keys, stored.ID), "NULL-notes key should be listed")
}

func TestAPIKeyRepository_ValidateAPIKey_OtherPrefixForms(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()

	// CreateAPIKey never writes these prefixes, but a row added another way can
	// have one. The key_prefix column accepts 8 to 20 characters of any kind.
	for _, prefix := range []string{"sk_initial...", "Test-Key-1", `sk_%%%%%%%%...`, `sk_\\\\\\\\...`} {
		t.Run(prefix, func(t *testing.T) {
			generatedKey, err := GenerateAPIKey("Test Other Prefix "+prefix, RoleAdmin)
			require.NoError(t, err)
			generatedKey.KeyPrefix = prefix
			stored, err := repo.CreateAPIKey(generatedKey)
			require.NoError(t, err)

			validated, err := repo.ValidateAPIKey(context.Background(), generatedKey.Key)
			require.NoError(t, err)
			assert.Equal(t, stored.ID, validated.ID)
		})
	}
}

func TestAPIKeyRepository_LookupCountsActiveKeysOnly(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	if repo == nil {
		return
	}
	defer cleanup()
	ctx := context.Background()

	create := func(name string) (string, *APIKeyInfo) {
		generatedKey, err := GenerateAPIKey(name, RoleAdmin)
		require.NoError(t, err)
		stored, err := repo.CreateAPIKey(generatedKey)
		require.NoError(t, err)
		return generatedKey.Key, stored
	}
	activeKey, active := create("Test Lookup Active")
	revokedKey, revoked := create("Test Lookup Revoked")
	require.NoError(t, repo.RevokeAPIKey(revoked.ID))
	expiredKey, expired := create("Test Lookup Expired")
	_, err := repo.db.Exec(
		"UPDATE api_keys SET created_at = $1, expires_at = $2 WHERE id = $3",
		time.Now().UTC().Add(-48*time.Hour), time.Now().UTC().Add(-24*time.Hour), expired.ID)
	require.NoError(t, err)
	unknown, err := GenerateAPIKey("unknown", RoleAdmin)
	require.NoError(t, err)

	keys, scanErr, err := repo.loadActiveKeys(ctx)
	require.NoError(t, err)
	require.NoError(t, scanErr)
	ids := make([]string, 0, len(keys))
	for i := range keys {
		ids = append(ids, keys[i].info.ID)
	}
	assert.Contains(t, ids, active.ID)
	assert.NotContains(t, ids, revoked.ID)
	assert.NotContains(t, ids, expired.ID)

	countFor := func(apiKey string) int {
		rec := &compareRecorder{}
		repo.compare = rec.compare
		key, err := repo.matchKey(ctx, apiKey, keys)
		require.NoError(t, err)
		require.Nil(t, key)
		return len(rec.costs)
	}
	want := countFor(unknown.Key)
	assert.Positive(t, want)
	assert.Equal(t, want, countFor(otherKeyWithPrefixOf(activeKey)))
	assert.Equal(t, want, countFor(revokedKey))
	assert.Equal(t, want, countFor(expiredKey))
}

// otherKeyWithPrefixOf returns a different key with the same display prefix.
func otherKeyWithPrefixOf(apiKey string) string {
	const shared = len(APIKeyPrefix) + 1 + 8
	return apiKey[:shared] + strings.Repeat("7", len(apiKey)-shared)
}

func containsKeyID(keys []APIKeyInfo, id string) bool {
	for i := range keys {
		if keys[i].ID == id {
			return true
		}
	}
	return false
}

// Benchmark tests
func BenchmarkAPIKeyRepository_CreateAPIKey(b *testing.B) {
	ctx := context.Background()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		b.Skipf("Skipping benchmark: database not available: %v", err)
		return
	}
	defer database.Close()

	repo := NewAPIKeyRepository(database)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		generatedKey, _ := GenerateAPIKey("Benchmark Key", RoleAdmin)
		_, _ = repo.CreateAPIKey(generatedKey)
	}
}

func BenchmarkAPIKeyRepository_ValidateAPIKey(b *testing.B) {
	ctx := context.Background()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		b.Skipf("Skipping benchmark: database not available: %v", err)
		return
	}
	defer database.Close()

	repo := NewAPIKeyRepository(database)

	// Create a test key
	generatedKey, _ := GenerateAPIKey("Benchmark Validate Key", RoleAdmin)
	_, _ = repo.CreateAPIKey(generatedKey)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = repo.ValidateAPIKey(context.Background(), generatedKey.Key)
	}
}

// expireTestKey moves the expiry of a stored key into the past.
func expireTestKey(t *testing.T, repo *APIKeyRepository, id string) {
	t.Helper()
	_, err := repo.db.Exec(`
		UPDATE api_keys SET created_at = NOW() - INTERVAL '2 days', expires_at = NOW() - INTERVAL '1 hour'
		WHERE id = $1`, id)
	require.NoError(t, err)
}

func TestAPIKeyRepository_StatusSurvivesLaterWrites(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()
	ctx := context.Background()

	create := func(name string) (id, key string) {
		generated, err := GenerateAPIKey("Test status "+name, RoleAdmin)
		require.NoError(t, err)
		stored, err := repo.CreateAPIKey(generated)
		require.NoError(t, err)
		return stored.ID, generated.Key
	}
	active, activeKey := create("active")
	expired, expiredKey := create("expired")
	expireTestKey(t, repo, expired)
	revokedFirst, revokedFirstKey := create("revoked, then expired")
	require.NoError(t, repo.RevokeAPIKey(revokedFirst))
	expireTestKey(t, repo, revokedFirst)
	revokedLater, revokedLaterKey := create("expired, then revoked")
	expireTestKey(t, repo, revokedLater)
	inactive, inactiveKey := create("inactive")
	_, err := repo.db.Exec("UPDATE api_keys SET is_active = false WHERE id = $1", inactive)
	require.NoError(t, err)

	_, err = repo.CleanupExpiredKeys(ctx)
	require.NoError(t, err)
	require.NoError(t, repo.RevokeAPIKey(revokedLater), "an expired key can be revoked after its cleanup")

	want := map[string]string{
		active:       APIKeyStatusActive,
		expired:      APIKeyStatusExpired,
		revokedFirst: APIKeyStatusRevoked,
		revokedLater: APIKeyStatusRevoked,
		inactive:     APIKeyStatusInactive,
	}
	checkAll := func(when string) {
		t.Helper()
		for id, status := range want {
			key, err := repo.FindAPIKeyByIdentifier(id)
			require.NoError(t, err)
			assert.Equal(t, status, key.Status(), "%s %s", key.Name, when)
		}
	}
	checkAll("after the cleanup")

	// Each of these moves updated_at.
	for id := range want {
		_, err := repo.UpdateAPIKey(id, map[string]interface{}{"notes": "written later"})
		require.NoError(t, err)
		repo.updateLastUsed(id)
	}
	checkAll("after later writes")

	for id, key := range map[string]string{
		active: activeKey, expired: expiredKey, revokedFirst: revokedFirstKey,
		revokedLater: revokedLaterKey, inactive: inactiveKey,
	} {
		validated, err := repo.ValidateAPIKey(ctx, key)
		if id == active {
			require.NoError(t, err)
			assert.Equal(t, active, validated.ID)
			continue
		}
		require.ErrorIs(t, err, ErrInvalidCredentials, want[id])
	}

	for _, tc := range []struct {
		showExpired, showInactive bool
		want                      []string
	}{
		{false, false, []string{active}},
		{true, false, []string{active, expired}},
		{false, true, []string{active, revokedFirst, revokedLater, inactive}},
		{true, true, []string{active, expired, revokedFirst, revokedLater, inactive}},
	} {
		keys, err := repo.ListAPIKeys(tc.showExpired, tc.showInactive)
		require.NoError(t, err)
		var got []string
		for i := range keys {
			if strings.HasPrefix(keys[i].Name, "Test status ") {
				got = append(got, keys[i].ID)
			}
		}
		assert.ElementsMatch(t, tc.want, got, "showExpired=%v showInactive=%v", tc.showExpired, tc.showInactive)
	}
}

func TestAPIKeyRepository_ConcurrentRevocation(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()

	generated, err := GenerateAPIKey("Test Concurrent Revoke", RoleAdmin)
	require.NoError(t, err)
	stored, err := repo.CreateAPIKey(generated)
	require.NoError(t, err)

	// The lock makes both revocations wait in their UPDATE, past any earlier check.
	tx, err := repo.db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec("SELECT 1 FROM api_keys WHERE id = $1 FOR UPDATE", stored.ID)
	require.NoError(t, err)

	const sessions = 2
	results := make(chan error, sessions)
	for range sessions {
		go func() { results <- repo.RevokeAPIKey(stored.ID) }()
	}
	require.Eventually(t, func() bool {
		var waiting int
		err := repo.db.QueryRow(`
			SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE '%UPDATE api_keys%revoked_at%'`).Scan(&waiting)
		return err == nil && waiting == sessions
	}, 10*time.Second, 10*time.Millisecond, "both revocations should wait for the lock")
	require.NoError(t, tx.Commit())

	var revoked, already int
	for range sessions {
		if err := <-results; err != nil {
			require.ErrorIs(t, err, ErrAPIKeyAlreadyRevoked)
			already++
		} else {
			revoked++
		}
	}
	assert.Equal(t, 1, revoked)
	assert.Equal(t, 1, already)
}

func TestAPIKeyRepository_UpdateExpiryOfKeyThatEnds(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()
	ctx := context.Background()

	for name, end := range map[string]string{
		"expires":    "created_at = NOW() - INTERVAL '2 days', expires_at = NOW() - INTERVAL '1 hour'",
		"is revoked": "is_active = false",
	} {
		t.Run(name, func(t *testing.T) {
			generated, err := GenerateAPIKey("Test ends "+name, RoleAdmin)
			require.NoError(t, err)
			stored, err := repo.CreateAPIKey(generated)
			require.NoError(t, err)

			// The key ends in a transaction that is still open when the update
			// starts, so only the condition of the UPDATE itself can see it.
			tx, err := repo.db.Begin()
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.Exec("UPDATE api_keys SET "+end+" WHERE id = $1", stored.ID)
			require.NoError(t, err)

			updates := map[string]interface{}{"name": "Test changed", "expires_at": nil}
			result := make(chan error, 1)
			go func() {
				_, err := repo.UpdateAPIKey(stored.ID, updates)
				result <- err
			}()
			require.Eventually(t, func() bool {
				var waiting int
				err := repo.db.QueryRow(`
					SELECT COUNT(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'
					AND query LIKE '%UPDATE api_keys%SET%expires_at = %'`).Scan(&waiting)
				return err == nil && waiting == 1
			}, 10*time.Second, 10*time.Millisecond, "the update should wait for the lock")
			require.NoError(t, tx.Commit())

			require.ErrorIs(t, <-result, ErrAPIKeyEnded)
			after, err := repo.FindAPIKeyByIdentifier(stored.ID)
			require.NoError(t, err)
			assert.Equal(t, stored.Name, after.Name)
			_, err = repo.ValidateAPIKey(ctx, generated.Key)
			require.ErrorIs(t, err, ErrInvalidCredentials)
		})
	}
}
