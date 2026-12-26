//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIKeyRevokedAtMigration pins migration 081 (#1818): it records the
// revocation of the keys that must have been revoked, and changes nothing else.
func TestAPIKeyRevokedAtMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	defer cleanup() // not t.Cleanup: it needs ctx, which ends with this function
	require.NoError(t, (&Migrator{db: database.DB}).Up(ctx))
	// Dropping the column drops the constraint on it.
	_, err = database.ExecContext(ctx, `ALTER TABLE api_keys DROP COLUMN revoked_at`)
	require.NoError(t, err)

	type key struct {
		name        string
		active      bool
		expires     string // relative to now; empty for never
		updated     string // relative to now
		wantRevoked bool
		id          uuid.UUID
	}
	keys := []key{
		{name: "active", active: true, updated: "-1 day"},
		{name: "active, expiry ahead", active: true, expires: "1 day", updated: "-1 day"},
		{name: "expired, not cleaned up", active: true, expires: "-1 hour", updated: "-1 day"},
		{name: "expired and cleaned up", expires: "-1 day", updated: "-23 hours"},
		{name: "revoked, never expires", updated: "-1 day", wantRevoked: true},
		{name: "revoked, expiry ahead", expires: "1 day", updated: "-1 day", wantRevoked: true},
		{name: "revoked before its expiry", expires: "-1 day", updated: "-2 days", wantRevoked: true},
		{name: "revoked, expiry ahead, clock set back", expires: "1 day", updated: "2 days", wantRevoked: true},
	}
	for i := range keys {
		k := &keys[i]
		k.id = uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO api_keys (id, name, key_hash, key_prefix, is_active, created_at, expires_at, updated_at)
			VALUES ($1, $2, $2, 'sk_test1234', $3, NOW() - INTERVAL '9 days',
			        NOW() + NULLIF($4, '')::interval, NOW() + $5::interval)`,
			k.id, k.name, k.active, k.expires, k.updated)
		require.NoError(t, err)
		// Rows that refer to a key must not get in the way of the ALTER TABLEs.
		_, err = database.ExecContext(ctx,
			`INSERT INTO api_key_roles (api_key_id, role_id) SELECT $1, id FROM roles WHERE name = 'admin'`, k.id)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `
			INSERT INTO ui_sessions (token_hash, api_key_id, expires_at)
			VALUES (md5($1::uuid::text), $1::uuid, NOW() + INTERVAL '1 hour')`, k.id)
		require.NoError(t, err)
	}

	type row struct {
		IsActive  bool       `db:"is_active"`
		ExpiresAt *time.Time `db:"expires_at"`
		UpdatedAt time.Time  `db:"updated_at"`
	}
	read := func(id uuid.UUID) (r row) {
		t.Helper()
		require.NoError(t, database.GetContext(ctx, &r,
			`SELECT is_active, expires_at, updated_at FROM api_keys WHERE id = $1`, id))
		return r
	}
	before := make(map[uuid.UUID]row)
	for _, k := range keys {
		before[k.id] = read(k.id)
	}

	migration, err := migrationFiles.ReadFile("081_api_key_revoked_at.sql")
	require.NoError(t, err)
	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	for _, k := range keys {
		assert.Equal(t, before[k.id], read(k.id), "%s: other columns stay", k.name)
		var revokedAt *time.Time
		require.NoError(t, database.GetContext(ctx, &revokedAt,
			`SELECT revoked_at FROM api_keys WHERE id = $1`, k.id))
		if !k.wantRevoked {
			assert.Nil(t, revokedAt, k.name)
			continue
		}
		if assert.NotNil(t, revokedAt, k.name) {
			assert.True(t, before[k.id].UpdatedAt.Equal(*revokedAt), k.name)
		}
	}

	t.Run("later writes set updated_at again", func(t *testing.T) {
		_, err := database.ExecContext(ctx, `UPDATE api_keys SET notes = 'x' WHERE id = $1`, keys[0].id)
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now(), read(keys[0].id).UpdatedAt, time.Minute)
	})

	t.Run("a revoked key cannot be active", func(t *testing.T) {
		_, err := database.ExecContext(ctx, `UPDATE api_keys SET is_active = true WHERE id = $1`, keys[4].id)
		assert.ErrorContains(t, err, "api_keys_revoked_inactive")
	})
}
