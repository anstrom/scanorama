// Integration tests for web UI sessions against PostgreSQL (skipped in short
// mode or when no test database is available).
package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/test/helpers"
)

func TestSessionRepository_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}
	ctx := context.Background()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("Skipping test: database not available: %v", err)
	}
	cfgID, err := configKeyID("cfg-session-key")
	require.NoError(t, err)
	t.Cleanup(func() {
		// DB-key sessions go with their keys (ON DELETE CASCADE).
		_, _ = database.Exec("DELETE FROM api_keys WHERE name LIKE 'Test Session%'")
		_, _ = database.Exec("DELETE FROM ui_sessions WHERE config_key_hash = $1", cfgID)
		database.Close()
	})

	keys := NewAPIKeyRepository(database)
	newKey := func(name string) (string, *APIKeyInfo) {
		gen, err := GenerateAPIKey(name)
		require.NoError(t, err)
		info, err := keys.CreateAPIKey(gen)
		require.NoError(t, err)
		return gen.Key, info
	}
	a := NewAuthenticator(true, []string{"cfg-session-key"}, database)

	t.Run("database key session ends when the key is revoked", func(t *testing.T) {
		raw, info := newKey("Test Session Revoke")
		token, _, err := a.Login(ctx, raw, time.Hour)
		require.NoError(t, err)
		assert.True(t, a.ValidateSession(ctx, token))

		require.NoError(t, keys.RevokeAPIKey(info.ID))
		assert.False(t, a.ValidateSession(ctx, token))
	})

	t.Run("deleting the key deletes its sessions", func(t *testing.T) {
		raw, info := newKey("Test Session Delete")
		token, _, err := a.Login(ctx, raw, time.Hour)
		require.NoError(t, err)

		_, err = database.Exec("DELETE FROM api_keys WHERE id = $1", info.ID)
		require.NoError(t, err)
		var n int
		require.NoError(t, database.Get(&n,
			"SELECT count(*) FROM ui_sessions WHERE token_hash = $1", HashToken(token)))
		assert.Zero(t, n)
	})

	t.Run("config key session, logout", func(t *testing.T) {
		token, _, err := a.Login(ctx, "cfg-session-key", time.Hour)
		require.NoError(t, err)
		assert.True(t, a.ValidateSession(ctx, token))

		require.NoError(t, a.Logout(ctx, token))
		assert.False(t, a.ValidateSession(ctx, token))
	})

	t.Run("expired sessions are rejected and cleaned up", func(t *testing.T) {
		// expires_at comes from the app clock and created_at from the DB clock
		// (CHECK expires_at > created_at), so leave a wide margin for skew
		// between the host and a containerised Postgres.
		token, _, err := a.Login(ctx, "cfg-session-key", time.Hour)
		require.NoError(t, err)
		later := NewAuthenticator(true, []string{"cfg-session-key"}, database)
		later.now = func() time.Time { return time.Now().UTC().Add(2 * time.Hour) }
		assert.False(t, later.ValidateSession(ctx, token))

		n, err := NewSessionRepository(database).DeleteExpiredSessions(ctx, time.Now().UTC().Add(2*time.Hour))
		require.NoError(t, err)
		assert.GreaterOrEqual(t, n, int64(1))
	})
}
