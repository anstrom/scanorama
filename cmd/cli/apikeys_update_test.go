package cli

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

const testDay = 24 * time.Hour

func TestParseAPIKeyExpiration(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"30d":     30 * testDay,
		"90m":     90 * time.Minute,
		"106751d": 106751 * testDay, // the most a time.Duration holds
	} {
		got, err := parseAPIKeyExpiration(value)
		require.NoError(t, err, value)
		require.NotNil(t, got, value)
		assert.WithinDuration(t, time.Now().Add(want), *got, time.Minute, value)
	}

	for _, value := range []string{"never", "Never", "NEVER"} {
		got, err := parseAPIKeyExpiration(value)
		require.NoError(t, err, value)
		assert.Nil(t, got, value)
	}

	for _, value := range []string{
		"0", "0d", "0h", "-1d", "-1h", "106752d", "213504d", "-213504d", "99999999999999999999d",
		"2562048h", "d", "1.5d", "tomorrow", "30",
	} {
		_, err := parseAPIKeyExpiration(value)
		assert.ErrorContains(t, err, `invalid expiration "`+value+`"`)
	}
}

func TestExecuteCreateAPIKeyExpiration(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	apiKeyName = "CLI create expiration"
	t.Cleanup(func() { _, _ = database.Exec("DELETE FROM api_keys WHERE name = 'CLI create expiration'") })
	stored := func() (n int) {
		require.NoError(t, database.Get(&n, "SELECT COUNT(*) FROM api_keys WHERE name = $1", apiKeyName))
		return n
	}

	for _, value := range []string{"0d", "-1h", "213504d", "soon"} {
		apiKeyExpiresIn = value
		_, err := captureCLIOutput(t, executeCreateAPIKey)
		require.ErrorContains(t, err, "invalid expiration", value)
	}
	assert.Zero(t, stored(), "no key is stored with an invalid expiration")

	apiKeyExpiresIn = "Never"
	output, err := captureCLIOutput(t, executeCreateAPIKey)
	require.NoError(t, err)
	assert.Contains(t, output, "Expires: Never")
	assert.Equal(t, 1, stored())
}

func TestExecuteUpdateAPIKeyExpiration(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, secret := createCLITestKey(t, database, "update expiration")
	update := func(name, expiresIn string) (string, error) {
		apiKeyName, apiKeyExpiresIn = name, expiresIn
		return captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, name != "", false) })
	}

	output, err := update("", "30d")
	require.NoError(t, err)
	got := readCLITestKey(t, database, key.ID)
	require.NotNil(t, got.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(30*testDay), *got.ExpiresAt, time.Minute)
	assert.Contains(t, output, "Expires: "+got.ExpiresAt.Format("2006-01-02 15:04:05 MST"))

	output, err = update("CLI renamed", "1h")
	require.NoError(t, err)
	got = readCLITestKey(t, database, key.ID)
	require.NotNil(t, got.ExpiresAt)
	expiry := *got.ExpiresAt
	assert.WithinDuration(t, time.Now().Add(time.Hour), expiry, time.Minute)
	assert.Equal(t, "CLI renamed", got.Name)
	assert.Contains(t, output, "Name: CLI renamed")

	// A command without --expires-in, or with an invalid one, leaves the expiry.
	_, err = update("CLI renamed again", "")
	require.NoError(t, err)
	for _, value := range []string{"0h", "-1d", "213504d", "soon"} {
		_, err = update("CLI must not be stored", value)
		require.ErrorContains(t, err, "invalid expiration", value)
	}
	got = readCLITestKey(t, database, key.ID)
	require.NotNil(t, got.ExpiresAt)
	assert.True(t, expiry.Equal(*got.ExpiresAt))
	assert.Equal(t, "CLI renamed again", got.Name)

	output, err = update("", "NEVER")
	require.NoError(t, err)
	assert.Nil(t, readCLITestKey(t, database, key.ID).ExpiresAt)
	assert.Contains(t, output, "Expires: Never")

	_, err = auth.NewAPIKeyRepository(database).ValidateAPIKey(context.Background(), secret)
	require.NoError(t, err)
}

func TestExecuteUpdateAPIKeyDoesNotReviveKey(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	ctx := context.Background()
	repo := auth.NewAPIKeyRepository(database)
	authenticator := auth.NewAuthenticator(true, nil, database)

	exec := func(t *testing.T, query, id string) {
		_, err := database.Exec(query, id)
		require.NoError(t, err)
	}
	const deactivate = "UPDATE api_keys SET is_active = false WHERE id = $1"
	for name, end := range map[string]func(t *testing.T, id string){
		"expired": func(t *testing.T, id string) { expireCLITestKey(t, database, id) },
		"expired and cleaned up": func(t *testing.T, id string) {
			expireCLITestKey(t, database, id)
			exec(t, deactivate, id)
		},
		"revoked": func(t *testing.T, id string) { require.NoError(t, repo.RevokeAPIKey(id)) },
		"revoked before its expiry": func(t *testing.T, id string) {
			exec(t, "UPDATE api_keys SET expires_at = NOW() + INTERVAL '1 day' WHERE id = $1", id)
			require.NoError(t, repo.RevokeAPIKey(id))
		},
	} {
		t.Run(name, func(t *testing.T) {
			key, secret := createCLITestKey(t, database, name)
			session, _, err := authenticator.Login(ctx, secret, time.Hour)
			require.NoError(t, err)
			end(t, key.ID)
			before := readCLITestKey(t, database, key.ID)

			for _, expiresIn := range []string{"30d", "never"} {
				apiKeyName, apiKeyExpiresIn = "CLI must not be stored", expiresIn
				output, err := captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, true, false) })
				require.ErrorIs(t, err, auth.ErrAPIKeyEnded)
				assert.ErrorContains(t, err, "create a new key instead")
				assert.Empty(t, output)

				// The cleanup of another package's test may run on this database,
				// so is_active and updated_at can change here.
				after := readCLITestKey(t, database, key.ID)
				assert.Equal(t, before.Name, after.Name)
				assert.Equal(t, before.ExpiresAt, after.ExpiresAt)
				_, err = repo.ValidateAPIKey(ctx, secret)
				require.ErrorIs(t, err, auth.ErrInvalidCredentials)
				assert.False(t, authenticator.ValidateSession(ctx, session))
			}

			apiKeyName, apiKeyNotes, apiKeyExpiresIn = "CLI ended "+name, "kept for the record", ""
			_, err = captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, true, false) })
			require.NoError(t, err, "name and notes can still change")
			after := readCLITestKey(t, database, key.ID)
			assert.Equal(t, "CLI ended "+name, after.Name)
			assert.Equal(t, "kept for the record", after.Notes)
			assert.False(t, after.IsValid())
		})
	}
}
