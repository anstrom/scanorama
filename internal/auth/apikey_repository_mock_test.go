// Package auth provides mock-based unit tests for the APIKeyRepository methods.
// These tests use go-sqlmock to simulate database interactions without requiring
// a live PostgreSQL instance, and complement the integration tests in
// apikey_repository_test.go.
package auth

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

// newMockRepo creates an APIKeyRepository backed by a sqlmock database.
// It returns the repository, the mock controller, and a cleanup function.
func newMockRepo(t *testing.T) (*APIKeyRepository, sqlmock.Sqlmock, func()) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	wrappedDB := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	repo := NewAPIKeyRepository(wrappedDB)
	cleanup := func() { _ = sqlDB.Close() }
	return repo, mock, cleanup
}

// apiKeyColumns lists the SELECT column order for most queries (no key_hash).
var apiKeyColumns = []string{
	"id", "name", "key_prefix", "created_at", "updated_at",
	"last_used_at", "expires_at", "is_active", "usage_count",
	"permissions", "created_by", "notes", "revoked_at", "role",
}

// apiKeyColumnsWithHash lists the SELECT column order for ValidateAPIKey
// (includes key_hash between key_prefix and created_at).
var apiKeyColumnsWithHash = []string{
	"id", "name", "key_prefix", "key_hash", "created_at", "updated_at",
	"last_used_at", "expires_at", "is_active", "usage_count",
	"permissions", "created_by", "notes", "role",
}

// ---------------------------------------------------------------------------
// TestMockNewAPIKeyRepository
// ---------------------------------------------------------------------------

func TestMockNewAPIKeyRepository(t *testing.T) {
	repo, _, cleanup := newMockRepo(t)
	defer cleanup()

	assert.NotNil(t, repo)
	assert.NotNil(t, repo.db)
}

// ---------------------------------------------------------------------------
// TestMockCreateAPIKey
// ---------------------------------------------------------------------------

func TestMockCreateAPIKey(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	generatedKey, err := GenerateAPIKey("Mock Test Key", RoleAdmin)
	require.NoError(t, err)

	now := time.Now().UTC()
	returnedID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	mock.ExpectQuery("INSERT INTO api_keys").
		WillReturnRows(
			sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).
				AddRow(returnedID, now, now),
		)

	keyInfo, err := repo.CreateAPIKey(generatedKey)

	require.NoError(t, err)
	require.NotNil(t, keyInfo)
	assert.Equal(t, returnedID, keyInfo.ID)
	assert.Equal(t, generatedKey.KeyInfo.Name, keyInfo.Name)
	assert.Equal(t, generatedKey.KeyPrefix, keyInfo.KeyPrefix)
	assert.True(t, keyInfo.IsActive)
	assert.Equal(t, 0, keyInfo.UsageCount)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockCreateAPIKey_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	generatedKey, err := GenerateAPIKey("Mock Error Key", RoleAdmin)
	require.NoError(t, err)

	mock.ExpectQuery("INSERT INTO api_keys").
		WillReturnError(errors.New("connection refused"))

	keyInfo, err := repo.CreateAPIKey(generatedKey)

	assert.Error(t, err)
	assert.Nil(t, keyInfo)
	assert.Contains(t, err.Error(), "failed to store API key")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// TestMockListAPIKeys
// ---------------------------------------------------------------------------

func TestMockListAPIKeys_ShowAll(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(
			"id-1", "Key One", "sk_aaaaaaaa...", now, now,
			nil, nil, true, 5, []byte(`{"read":true}`), nil, "first key", nil, RoleAdmin,
		).
		AddRow("id-2", "Key Two", "sk_bbbbbbbb...", now, now, nil, nil, false, 0, []byte(`{}`), nil, "", now, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	keys, err := repo.ListAPIKeys(true, true)

	require.NoError(t, err)
	assert.Len(t, keys, 2)
	assert.Equal(t, "id-1", keys[0].ID)
	assert.Equal(t, "Key One", keys[0].Name)
	assert.True(t, keys[0].IsActive)
	assert.Equal(t, true, keys[0].Permissions["read"])
	assert.Equal(t, "id-2", keys[1].ID)
	assert.False(t, keys[1].IsActive)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_ActiveOnly(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("id-1", "Active Key", "sk_aaaaaaaa...", now, now, nil, nil, true, 0,
			[]byte(`{}`), nil, "", nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	keys, err := repo.ListAPIKeys(false, false)

	require.NoError(t, err)
	assert.Len(t, keys, 1)
	assert.True(t, keys[0].IsActive)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_Empty(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows(apiKeyColumns))

	keys, err := repo.ListAPIKeys(true, true)

	require.NoError(t, err)
	assert.Empty(t, keys)
	assert.NotNil(t, keys)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").
		WillReturnError(errors.New("query failed"))

	keys, err := repo.ListAPIKeys(false, false)

	assert.Error(t, err)
	assert.Nil(t, keys)
	assert.Contains(t, err.Error(), "failed to query API keys")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_ShowExpiredNotInactive(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	past := time.Now().UTC().Add(-24 * time.Hour)
	now := time.Now().UTC()
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("id-exp", "Expired Key", "sk_cccccccc...", past, past, nil, &past, true, 0,
			[]byte(`{}`), nil, "", nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	keys, err := repo.ListAPIKeys(true, false)

	require.NoError(t, err)
	assert.Len(t, keys, 1)
	assert.Equal(t, "id-exp", keys[0].ID)
	assert.True(t, keys[0].ExpiresAt.Before(now))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_NullPermissions(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	// permissions column is nil/empty — should default to an empty map.
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("id-1", "Null Perms Key", "sk_aaaaaaaa...", now, now, nil, nil, true, 0,
			[]byte(nil), nil, "", nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	keys, err := repo.ListAPIKeys(true, true)

	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.NotNil(t, keys[0].Permissions)
	assert.Empty(t, keys[0].Permissions)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// TestMockFindAPIKeyByIdentifier
// ---------------------------------------------------------------------------

func TestMockListAPIKeys_NullNotes(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("id-1", "Null Notes", "sk_aaaaaaaa...", now, now, nil, nil, true, 0,
			[]byte(`{}`), nil, nil, nil, RoleAdmin).
		AddRow("id-2", "With Notes", "sk_bbbbbbbb...", now, now, nil, nil, true, 0,
			[]byte(`{}`), nil, "hello", nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	keys, err := repo.ListAPIKeys(true, true)

	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Empty(t, keys[0].Notes)
	assert.Equal(t, "hello", keys[1].Notes)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_NullNotes(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Null Notes", "sk_aaaaaaaa...", now, now, nil, nil, true, 0, []byte(`{}`), nil, nil, nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	key, err := repo.FindAPIKeyByIdentifier(id)

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Empty(t, key.Notes)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_ByUUID_Found(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "UUID Key", "sk_aaaaaaaa...", now, now, nil, nil, true, 0, []byte(`{}`), nil, "", nil, RoleAdmin)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	key, err := repo.FindAPIKeyByIdentifier(id)

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Equal(t, id, key.ID)
	assert.Equal(t, "UUID Key", key.Name)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_ByPrefix_Found(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("id-prefix", "Prefix Key", "sk_abcd1234...", now, now, nil, nil, true, 3,
			[]byte(`{}`), nil, "note", nil, RoleAdmin)

	// "sk_abcd" is not a valid UUID so FindAPIKeyByIdentifier uses the prefix path.
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	key, err := repo.FindAPIKeyByIdentifier("sk_abcd")

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Equal(t, "id-prefix", key.ID)
	assert.Equal(t, 3, key.UsageCount)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_NotFound_UUID(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "00000000-0000-0000-0000-000000000000"
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

	key, err := repo.FindAPIKeyByIdentifier(id)

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "API key not found")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_NotFound_Prefix(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

	key, err := repo.FindAPIKeyByIdentifier("sk_notexist")

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "API key not found")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").
		WillReturnError(errors.New("db timeout"))

	key, err := repo.FindAPIKeyByIdentifier("some-prefix")

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "failed to query API key")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// TestMockUpdateAPIKey
// ---------------------------------------------------------------------------

func TestMockUpdateAPIKey_Success(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

	// Expect the UPDATE exec.
	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Expect the follow-up SELECT from FindAPIKeyByIdentifier (UUID path).
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Updated Name", "sk_aaaaaaaa...", now, now, nil, nil, true, 0, []byte(`{}`), nil, "", nil, RoleAdmin)
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	updates := map[string]interface{}{"name": "Updated Name"}
	key, err := repo.UpdateAPIKey(id, updates)

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Equal(t, "Updated Name", key.Name)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockUpdateAPIKey_MultipleFields(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	expiresAt := now.Add(48 * time.Hour)

	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 1))

	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Multi Update", "sk_aaaaaaaa...", now, now, nil, &expiresAt, true, 0,
			nil, nil, "new note", nil, RoleAdmin)
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	updates := map[string]interface{}{
		"name":       "Multi Update",
		"notes":      "new note",
		"expires_at": expiresAt,
	}
	key, err := repo.UpdateAPIKey(id, updates)

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Equal(t, "Multi Update", key.Name)
	assert.Equal(t, "new note", key.Notes)
	assert.NotNil(t, key.ExpiresAt)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockUpdateAPIKey_UnsupportedField(t *testing.T) {
	repo, _, cleanup := newMockRepo(t)
	defer cleanup()

	// Returns early before any DB call.
	updates := map[string]interface{}{"is_active": false}
	key, err := repo.UpdateAPIKey("some-id", updates)

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "unsupported update field")
}

func TestMockUpdateAPIKey_NotFound(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	// UPDATE affects 0 rows.
	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 0))

	updates := map[string]interface{}{"name": "Ghost"}
	key, err := repo.UpdateAPIKey("12345678-1234-1234-1234-123456789abc", updates)

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "API key not found")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockUpdateAPIKey_ExpiryNotFound(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

	_, err := repo.UpdateAPIKey("12345678-1234-1234-1234-123456789abc", map[string]interface{}{"expires_at": nil})

	require.ErrorContains(t, err, "API key not found")
	require.NotErrorIs(t, err, ErrAPIKeyEnded)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockUpdateAPIKey_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnError(errors.New("update failed"))

	updates := map[string]interface{}{"notes": "new note"}
	key, err := repo.UpdateAPIKey("12345678-1234-1234-1234-123456789abc", updates)

	assert.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "failed to update API key")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockUpdateAPIKey_EmptyUpdates_CallsFind(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

	// Empty updates → delegates directly to FindAPIKeyByIdentifier; no UPDATE.
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Unchanged", "sk_aaaaaaaa...", now, now, nil, nil, true, 0, []byte(`{}`), nil, "", nil, RoleAdmin)
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	key, err := repo.UpdateAPIKey(id, map[string]interface{}{})

	require.NoError(t, err)
	require.NotNil(t, key)
	assert.Equal(t, "Unchanged", key.Name)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// TestMockRevokeAPIKey
// ---------------------------------------------------------------------------

func TestMockRevokeAPIKey_Success(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 1))

	err := repo.RevokeAPIKey("12345678-1234-1234-1234-123456789abc")

	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockRevokeAPIKey_ByPrefix(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Now().UTC()
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Prefix Key", "sk_abcd1234...", now, now, nil, nil, true, 0, []byte(`{}`), nil, "", nil, RoleAdmin)
	mock.ExpectQuery(`WHERE key_prefix ILIKE \$1`).WithArgs(`sk\_abcd1234`).WillReturnRows(rows)
	mock.ExpectExec(`WHERE id = \$2\s+AND revoked_at IS NULL$`).WithArgs(sqlmock.AnyArg(), id).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err := repo.RevokeAPIKey("sk_abcd1234")

	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockRevokeAPIKey_NotFound(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

	err := repo.RevokeAPIKey("nonexistent-prefix")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API key not found")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockRevokeAPIKey_AlreadyRevoked(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	id := "12345678-1234-1234-1234-123456789abc"
	now := time.Now().UTC()
	mock.ExpectExec(`AND revoked_at IS NULL$`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Revoked", "sk_aaaaaaaa...", now, now, nil, nil, false, 0, nil, nil, "", now, RoleAdmin))

	require.ErrorIs(t, repo.RevokeAPIKey(id), ErrAPIKeyAlreadyRevoked)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockRevokeAPIKey_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnError(errors.New("exec error"))

	err := repo.RevokeAPIKey("12345678-1234-1234-1234-123456789abc")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to revoke API key")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_RowError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Now().UTC()
	rows := sqlmock.NewRows(apiKeyColumns).
		AddRow("first", "First Key", "sk_aaaa1111...", now, now, nil, nil, true, 0,
			[]byte(`{}`), nil, "", nil, RoleAdmin).
		AddRow("second", "Second Key", "sk_aaaa2222...", now, now, nil, nil, true, 0,
			[]byte(`{}`), nil, "", nil, RoleAdmin).
		RowError(1, errors.New("connection interrupted"))
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	key, err := repo.FindAPIKeyByIdentifier("sk_aaaa")
	require.ErrorContains(t, err, "connection interrupted")
	assert.Nil(t, key)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_NotFoundDoesNotRepeatAKey(t *testing.T) {
	generated, err := GenerateAPIKey("leak check", RoleAdmin)
	require.NoError(t, err)

	key := generated.Key
	for _, identifier := range []string{
		key, " " + key + "\n", `"` + key + `"`, strings.ToUpper(key),
		key[:15], key[:20], key[:21], // whole keys by IsValidAPIKeyFormat
		"0123456789abcdef0123456789abcdef", // a key from the config file, and a UUID without hyphens
	} {
		repo, mock, cleanup := newMockRepo(t)
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

		_, err = repo.FindAPIKeyByIdentifier(identifier)

		require.ErrorContains(t, err, "API key not found")
		assert.EqualError(t, err,
			"API key not found: pass the ID or key prefix that apikeys list prints, not the key")
		assert.NoError(t, mock.ExpectationsWereMet())
		cleanup()
	}
}

func TestMockWriteAPIKey_NotFoundDoesNotRepeatAKey(t *testing.T) {
	const configKey = "0123456789abcdef0123456789abcdef" // also a UUID without hyphens
	const notFound = "API key not found: pass the ID or key prefix that apikeys list prints, not the key"
	for name, tc := range map[string]struct {
		looksUp bool
		write   func(*APIKeyRepository) error
	}{
		"rename": {false, func(r *APIKeyRepository) error {
			_, err := r.UpdateAPIKey(configKey, map[string]interface{}{"name": "x"})
			return err
		}},
		"change the expiry": {true, func(r *APIKeyRepository) error {
			_, err := r.UpdateAPIKey(configKey, map[string]interface{}{"expires_at": nil})
			return err
		}},
		"revoke": {true, func(r *APIKeyRepository) error { return r.RevokeAPIKey(configKey) }},
	} {
		t.Run(name, func(t *testing.T) {
			repo, mock, cleanup := newMockRepo(t)
			defer cleanup()
			mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 0))
			if tc.looksUp {
				mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))
			}

			assert.EqualError(t, tc.write(repo), notFound)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestMockFindAPIKeyByIdentifier_Ambiguous(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns).
		AddRow("id-1", "Active", "sk_a", now, now, nil, nil, true, 0, nil, nil, "", nil, RoleAdmin).
		AddRow("id-2", "Expired", "sk_b", now, now, nil, past, true, 0, nil, nil, "", nil, RoleAdmin).
		AddRow("id-3", "Cleaned up", "sk_c", now, now, nil, past, false, 0, nil, nil, "", nil, RoleAdmin).
		AddRow("id-4", "Revoked", "sk_d", now, now, nil, nil, false, 0, nil, nil, "", now, RoleAdmin))

	_, err := repo.FindAPIKeyByIdentifier("sk_secret123456789")

	assert.EqualError(t, err, `ambiguous API key identifier. Use one of these full IDs:
  id-1 ("Active", prefix "sk_a")
  id-2 ("Expired", prefix "sk_b"), expired
  id-3 ("Cleaned up", prefix "sk_c"), expired
  id-4 ("Revoked", prefix "sk_d"), revoked`)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockFindAPIKeyByIdentifier_NotFoundRepeatsOtherIdentifiers(t *testing.T) {
	for _, identifier := range []string{
		"sk_abcd2345...", "sk_abcd2345", "d07e1d00...", "D07E1D00-0000-4000-8000-000000000001",
	} {
		repo, mock, cleanup := newMockRepo(t)
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns))

		_, err := repo.FindAPIKeyByIdentifier(" " + identifier + "\t")

		assert.EqualError(t, err, `API key not found: "`+identifier+`"`)
		assert.NoError(t, mock.ExpectationsWereMet())
		cleanup()
	}
}

// ---------------------------------------------------------------------------
// TestMockValidateAPIKey
// ---------------------------------------------------------------------------

// TestMockValidateAPIKey_InvalidFormat checks the early-return path before any
// DB interaction takes place.
func TestMockValidateAPIKey_InvalidFormat(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	// No DB calls expected.
	result, err := repo.ValidateAPIKey(context.Background(), "not-a-valid-key")

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid API key format")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMockValidateAPIKey_EmptyKey exercises the empty-string early return.
func TestMockValidateAPIKey_EmptyKey(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	result, err := repo.ValidateAPIKey(context.Background(), "")

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMockValidateAPIKey_NoRows tests the path where the DB returns an empty
// result set — all active keys were checked and none matched.
func TestMockValidateAPIKey_NoRows(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash))

	// Generate a validly-formatted key that passes IsValidAPIKeyFormat.
	gen, err := GenerateAPIKey("throwaway", RoleAdmin)
	require.NoError(t, err)

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "invalid API key")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMockValidateAPIKey_DBError covers the failure path when the SELECT itself
// returns an error.
func TestMockValidateAPIKey_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectQuery("SELECT").
		WillReturnError(errors.New("connection lost"))

	gen, err := GenerateAPIKey("error key", RoleAdmin)
	require.NoError(t, err)

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to query API keys for validation")
	assert.NotErrorIs(t, err, ErrInvalidCredentials)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMockValidateAPIKey_Match generates a real key+hash pair so that the
// bcrypt comparison inside ValidateAPIKey succeeds. The goroutine-launched
// updateLastUsed will fire an UPDATE; we disable ordered matching so sqlmock
// does not treat any unmatched expectation as a fatal failure.
func TestMockValidateAPIKey_Match(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	// Allow expectations to be matched out of order so the background
	// updateLastUsed goroutine does not cause a spurious failure.
	mock.MatchExpectationsInOrder(false)

	wrappedDB := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	repo := NewAPIKeyRepository(wrappedDB)

	gen, err := GenerateAPIKey("Validated Key", RoleAdmin)
	require.NoError(t, err)
	const fakeHash = "$2a$12$fakehashmatch"
	repo.compare = func(apiKey, storedHash string) error {
		if storedHash == fakeHash && apiKey == gen.Key {
			return nil
		}
		return errors.New("mismatch")
	}

	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	keyID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	rows := sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(
			keyID, "Validated Key", gen.KeyPrefix, fakeHash,
			now, now, // created_at, updated_at
			nil, nil, // last_used_at, expires_at
			true, 0, // is_active, usage_count
			[]byte(`{}`),
			nil, // created_by
			"",  // notes
			RoleOperator,
		)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)
	mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 1))

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, keyID, result.ID)
	assert.Equal(t, "Validated Key", result.Name)
	assert.Equal(t, RoleOperator, result.Role)
	waitForExpectations(t, mock)
}

// validationRow builds a ValidateAPIKey result row whose notes column is given
// verbatim, so callers can pass nil to simulate a NULL notes value.
func validationRow(id, name, prefix, hash string, notes any) []driver.Value {
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	return []driver.Value{
		id, name, prefix, hash,
		now, now, // created_at, updated_at
		nil, nil, // last_used_at, expires_at
		true, 0, // is_active, usage_count
		[]byte(`{}`),
		nil, // created_by
		notes,
		RoleAdmin,
	}
}

func TestMockValidateAPIKey_NullNotes(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	mock.MatchExpectationsInOrder(false)
	repo := NewAPIKeyRepository(&db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")})

	gen, err := GenerateAPIKey("Null Notes Key", RoleAdmin)
	require.NoError(t, err)
	const fakeHash = "$2a$12$fakehashnullnotes"
	repo.compare = func(apiKey, storedHash string) error {
		if storedHash == fakeHash && apiKey == gen.Key {
			return nil
		}
		return errors.New("mismatch")
	}

	keyID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	// Another active key with NULL notes is listed first, then the matching
	// key, which also has NULL notes.
	rows := sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(validationRow("other-id", "Other Key", "sk_other123", "$2a$12$notamatch", nil)...).
		AddRow(validationRow(keyID, "Null Notes Key", gen.KeyPrefix, fakeHash, nil)...)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)
	mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 1))

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, keyID, result.ID)
	assert.Empty(t, result.Notes)
	waitForExpectations(t, mock)
}

func TestMockValidateAPIKey_SkipsUnscannableRow(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	mock.MatchExpectationsInOrder(false)
	repo := NewAPIKeyRepository(&db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")})

	gen, err := GenerateAPIKey("Good Key", RoleAdmin)
	require.NoError(t, err)
	const fakeHash = "$2a$12$fakehashgoodkey"
	repo.compare = func(apiKey, storedHash string) error {
		if storedHash == fakeHash && apiKey == gen.Key {
			return nil
		}
		return errors.New("mismatch")
	}

	// A usage_count that cannot convert to int makes the first row fail to scan.
	bad := validationRow("bad-id", "Bad Key", "sk_bad12345", "$2a$12$notamatch", "")
	bad[9] = "not-a-number"
	keyID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	rows := sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(bad...).
		AddRow(validationRow(keyID, "Good Key", gen.KeyPrefix, fakeHash, "")...)

	mock.ExpectQuery("SELECT").WillReturnRows(rows)
	mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 1))

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	require.NoError(t, err, "a bad row must not block validation of other keys")
	require.NotNil(t, result)
	assert.Equal(t, keyID, result.ID)
	waitForExpectations(t, mock)
}

func TestMockValidateAPIKey_NoMatchReportsScanError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	gen, err := GenerateAPIKey("Unmatched Key", RoleAdmin)
	require.NoError(t, err)

	bad := validationRow("bad-id", "Bad Key", "sk_bad12345", "$2a$12$notamatch", "")
	bad[9] = "not-a-number"
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).AddRow(bad...))

	result, err := repo.ValidateAPIKey(context.Background(), gen.Key)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to scan API key for validation")
	assert.NotErrorIs(t, err, ErrInvalidCredentials)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// TestMockCleanupExpiredKeys
// ---------------------------------------------------------------------------

func TestMockCleanupExpiredKeys_SomeExpired(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 3))

	n, err := repo.CleanupExpiredKeys(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockCleanupExpiredKeys_NoneExpired(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 0))

	n, err := repo.CleanupExpiredKeys(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 0, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockCleanupExpiredKeys_DBError(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	mock.ExpectExec("UPDATE").
		WillReturnError(errors.New("cleanup failed"))

	n, err := repo.CleanupExpiredKeys(context.Background())

	assert.Error(t, err)
	assert.Equal(t, 0, n)
	assert.Contains(t, err.Error(), "failed to cleanup expired API keys")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMockListAPIKeys_FiltersByStatus(t *testing.T) {
	now := time.Now().UTC()
	created, past := now.Add(-2*time.Hour), now.Add(-time.Hour)

	for _, tc := range []struct {
		showExpired, showInactive bool
		want                      []string
	}{
		{false, false, []string{"active"}},
		{true, false, []string{"active", "expired", "cleaned up"}},
		{false, true, []string{"active", "revoked", "revoked, then expired", "inactive"}},
		{true, true, []string{"active", "expired", "cleaned up", "revoked", "revoked, then expired", "inactive"}},
	} {
		repo, mock, cleanup := newMockRepo(t)
		rows := sqlmock.NewRows(apiKeyColumns)
		addKey := func(id string, expiresAt any, active bool, revokedAt any) {
			rows.AddRow(id, "Key", "sk_aaaaaaaa...", created, now, nil, expiresAt, active, 0,
				nil, nil, "", revokedAt, RoleAdmin)
		}
		addKey("active", nil, true, nil)
		addKey("expired", past, true, nil)
		addKey("cleaned up", past, false, nil)
		addKey("revoked", nil, false, now)
		addKey("revoked, then expired", past, false, now)
		addKey("inactive", nil, false, nil)
		mock.ExpectQuery("SELECT").WillReturnRows(rows)

		keys, err := repo.ListAPIKeys(tc.showExpired, tc.showInactive)

		require.NoError(t, err)
		got := make([]string, 0, len(keys))
		for i := range keys {
			got = append(got, keys[i].ID)
		}
		assert.Equal(t, tc.want, got, "showExpired=%v showInactive=%v", tc.showExpired, tc.showInactive)
		assert.NoError(t, mock.ExpectationsWereMet())
		cleanup()
	}
}
