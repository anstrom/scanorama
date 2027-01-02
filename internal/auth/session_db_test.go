//go:build integration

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

const testDBIssuer = "https://login.example.test/session-db-test/v2.0"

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
		_, _ = database.Exec("DELETE FROM ui_sessions WHERE oidc_issuer = $1", testDBIssuer)
		database.Close()
	})

	keys := NewAPIKeyRepository(database)
	newKey := func(name string) (string, *APIKeyInfo) {
		gen, err := GenerateAPIKey(name, RoleAdmin)
		require.NoError(t, err)
		info, err := keys.CreateAPIKey(gen)
		require.NoError(t, err)
		return gen.Key, info
	}
	a := NewAuthenticator(true, []string{"cfg-session-key"}, database).WithOIDCIssuer(testDBIssuer)

	t.Run("database key session ends when the key is revoked", func(t *testing.T) {
		raw, info := newKey("Test Session Revoke")
		token, _, err := a.Login(ctx, raw, time.Hour)
		require.NoError(t, err)
		assert.True(t, a.ValidateSession(ctx, token))
		cred := Credential{APIKey: info}
		role, err := a.CurrentKeyRole(ctx, cred)
		require.NoError(t, err)
		assert.Equal(t, RoleAdmin, role)

		_, err = keys.UpdateAPIKey(info.ID, map[string]any{"role": RoleReadonly})
		require.NoError(t, err)
		role, err = a.CurrentKeyRole(ctx, cred)
		require.NoError(t, err)
		assert.Equal(t, RoleReadonly, role)

		require.NoError(t, keys.RevokeAPIKey(info.ID))
		assert.False(t, a.ValidateSession(ctx, token))
		_, err = a.CurrentKeyRole(ctx, cred)
		require.ErrorIs(t, err, ErrInvalidCredentials)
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

	t.Run("oidc session round trip, list and revoke", func(t *testing.T) {
		id := OIDCIdentity{
			Issuer: testDBIssuer, Subject: "oid-db-1", DisplayName: "Ada Lovelace",
			Username: "ada@contoso.example", Role: RoleOperator,
		}
		token, _, err := a.LoginOIDC(ctx, id, time.Hour)
		require.NoError(t, err)

		info, err := a.Session(ctx, token)
		require.NoError(t, err)
		assert.Equal(t, SessionMethodOIDC, info.Method)
		assert.Equal(t, "Ada Lovelace", info.DisplayName)
		assert.Equal(t, RoleOperator, info.Role)
		assert.Equal(t, "oid-db-1", info.Subject)
		assert.Equal(t, "ada@contoso.example", info.Username)

		list, err := a.ListSessions(ctx)
		require.NoError(t, err)
		var listed bool
		for _, s := range list {
			listed = listed || s.ID == info.ID
		}
		assert.True(t, listed)

		require.NoError(t, a.RevokeSession(ctx, info.ID))
		assert.False(t, a.ValidateSession(ctx, token))
		assert.ErrorIs(t, a.RevokeSession(ctx, info.ID), ErrSessionNotFound)
	})

	t.Run("oidc session is rejected by another issuer", func(t *testing.T) {
		token, _, err := a.LoginOIDC(ctx,
			OIDCIdentity{Issuer: testDBIssuer, Subject: "oid-db-2", Role: RoleReadonly}, time.Hour)
		require.NoError(t, err)
		other := NewAuthenticator(true, nil, database).WithOIDCIssuer("https://other.example/v2.0")
		assert.False(t, other.ValidateSession(ctx, token))
	})

	t.Run("schema rejects an unknown oidc role and a second credential", func(t *testing.T) {
		repo := NewSessionRepository(database)
		exp := time.Now().UTC().Add(time.Hour)
		err := repo.CreateSession(ctx, HashToken("bad-role"), Credential{OIDC: &OIDCIdentity{
			Issuer: testDBIssuer, Subject: "oid-db-3", Role: "root",
		}}, exp)
		assert.Error(t, err)

		_, err = database.Exec(`INSERT INTO ui_sessions
			(token_hash, config_key_hash, oidc_issuer, oidc_subject, role, expires_at)
			VALUES ($1, $2, $3, 'oid-db-4', 'admin', $4)`,
			HashToken("two-creds"), cfgID, testDBIssuer, exp)
		assert.Error(t, err)

		// OIDC columns on a key session.
		_, err = database.Exec(`INSERT INTO ui_sessions (token_hash, config_key_hash, role, expires_at)
			VALUES ($1, $2, 'admin', $3)`, HashToken("key-with-role"), cfgID, exp)
		assert.Error(t, err)
		_, err = database.Exec(`INSERT INTO ui_sessions (token_hash, config_key_hash, display_name, expires_at)
			VALUES ($1, $2, 'Ada', $3)`, HashToken("key-with-name"), cfgID, exp)
		assert.Error(t, err)
	})

	t.Run("revoking a user's sessions", func(t *testing.T) {
		id := OIDCIdentity{Issuer: testDBIssuer, Subject: "oid-db-5", Role: RoleAdmin}
		first, _, err := a.LoginOIDC(ctx, id, time.Hour)
		require.NoError(t, err)
		second, _, err := a.LoginOIDC(ctx, id, time.Hour)
		require.NoError(t, err)

		n, err := a.RevokeUserSessions(ctx, "oid-db-5")
		require.NoError(t, err)
		assert.Equal(t, int64(2), n)
		assert.False(t, a.ValidateSession(ctx, first))
		assert.False(t, a.ValidateSession(ctx, second))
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
