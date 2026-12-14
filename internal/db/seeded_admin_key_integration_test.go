//go:build integration

package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seededAdminKeyHash is the bcrypt hash migration 001 seeded as an active admin key.
const seededAdminKeyHash = "$2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6TtxMQJqhN8/lewQ9L93Y0X9F8/oa"

// TestMigration035_RemovesSeededAdminKey checks that migration 035 deletes the
// seeded key when it was never used, deactivates it when it was, and leaves
// every other key alone.
func TestMigration035_RemovesSeededAdminKey(t *testing.T) {
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanups below need the connection.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile("035_remove_seeded_admin_key.sql")
	require.NoError(t, err)

	// The test DB is fully migrated, so 035 has already removed the seeded key.
	var seeded int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM api_keys WHERE key_hash = $1 AND is_active`, seededAdminKeyHash).Scan(&seeded))
	assert.Zero(t, seeded, "a migrated database must not hold the seeded admin key")

	insertKey := func(t *testing.T, name, hash string, usage int) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO api_keys (id, name, key_hash, key_prefix, usage_count, last_used_at)
			 VALUES ($1, $2, $3, 'sk_test1234', $4, CASE WHEN $4 > 0 THEN NOW() END)`,
			id, name, hash, usage)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM api_keys WHERE id = $1`, id)
		})
		return id
	}
	assignAdmin := func(t *testing.T, keyID uuid.UUID) {
		_, err := database.ExecContext(ctx,
			`INSERT INTO api_key_roles (api_key_id, role_id) SELECT $1, id FROM roles WHERE name = 'admin'`, keyID)
		require.NoError(t, err)
	}
	isActive := func(t *testing.T, id uuid.UUID) (active, found bool) {
		err := database.QueryRowContext(ctx, `SELECT is_active FROM api_keys WHERE id = $1`, id).Scan(&active)
		if err == sql.ErrNoRows {
			return false, false
		}
		require.NoError(t, err)
		return active, true
	}

	// Clear a seeded row a killed earlier run may have left behind (key_hash is unique).
	_, err = database.ExecContext(ctx, `DELETE FROM api_keys WHERE key_hash = $1`, seededAdminKeyHash)
	require.NoError(t, err)

	other := insertKey(t, "Test 035 other key", "$2a$12$"+uuid.NewString(), 0)

	t.Run("unused seeded key is deleted with its roles", func(t *testing.T) {
		seededID := insertKey(t, "Initial Admin Key (CHANGE IMMEDIATELY)", seededAdminKeyHash, 0)
		assignAdmin(t, seededID)

		_, err := database.ExecContext(ctx, string(migration))
		require.NoError(t, err)

		_, found := isActive(t, seededID)
		assert.False(t, found, "unused seeded key should be deleted")
		var roles int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM api_key_roles WHERE api_key_id = $1`, seededID).Scan(&roles))
		assert.Zero(t, roles)
	})

	t.Run("used seeded key is deactivated, not deleted", func(t *testing.T) {
		seededID := insertKey(t, "Initial Admin Key (CHANGE IMMEDIATELY)", seededAdminKeyHash, 3)

		_, err := database.ExecContext(ctx, string(migration))
		require.NoError(t, err)

		active, found := isActive(t, seededID)
		require.True(t, found, "used seeded key should be kept for review")
		assert.False(t, active)
	})

	active, found := isActive(t, other)
	require.True(t, found, "other keys must not be deleted")
	assert.True(t, active, "other keys must stay active")
}
