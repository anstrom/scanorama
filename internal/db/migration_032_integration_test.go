//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration032_BackfillsRolesWithoutDefault(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "032_").Up(ctx))
	_, err := database.ExecContext(ctx, `
		INSERT INTO api_keys (name, key_prefix, key_hash, created_at, expires_at, is_active, revoked_at)
		VALUES ('Active fixture', 'fake_active', 'fake-active-hash', now(), NULL, true, NULL),
		       ('Expired fixture', 'fake_expired', 'fake-expired-hash', now() - interval '2 days',
		        now() - interval '1 day', true, NULL),
		       ('Revoked fixture', 'fake_revoked', 'fake-revoked-hash', now(), NULL, false, now())`)
	require.NoError(t, err)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	var states []string
	require.NoError(t, database.SelectContext(ctx, &states, `
		SELECT name || ':' || role || ':' || is_active || ':' ||
		       (expires_at IS NOT NULL AND expires_at <= now()) || ':' || (revoked_at IS NOT NULL)
		FROM api_keys`))
	assert.ElementsMatch(t, []string{
		"Active fixture:admin:true:false:false",
		"Expired fixture:admin:true:true:false",
		"Revoked fixture:admin:false:false:true",
	}, states)
	_, err = database.ExecContext(ctx, `INSERT INTO api_keys (name, key_prefix, key_hash)
		VALUES ('Missing role', 'fake_missing', 'fake-missing-hash')`)
	assert.ErrorContains(t, err, `null value in column "role"`)
	_, err = database.ExecContext(ctx, `UPDATE api_keys SET role = 'unknown'`)
	assert.ErrorContains(t, err, "api_keys_role_check")
	for _, role := range []string{"admin", "operator", "readonly"} {
		_, err = database.ExecContext(ctx, `UPDATE api_keys SET role = $1 WHERE name = 'Active fixture'`, role)
		require.NoError(t, err)
	}
}
