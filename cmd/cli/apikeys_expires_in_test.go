package cli

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const emptyExpiresInError = "--expires-in must not be empty"

func TestAPIKeysRejectEmptyExpiresIn(t *testing.T) {
	for name, args := range map[string][]string{
		"create":                 {"apikeys", "create", "--name", "CLI empty", "--expires-in", ""},
		"create with equals":     {"apikeys", "create", "--name", "CLI empty", "--expires-in="},
		"update":                 {"apikeys", "update", "some-key", "--expires-in", ""},
		"update with other flag": {"apikeys", "update", "some-key", "--name", "x", "--expires-in="},
		"update alias":           {"apikeys", "edit", "some-key", "--expires-in="},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := executeCommand(args...)
			require.ErrorContains(t, err, emptyExpiresInError)
		})
	}
}

func TestAPIKeysExpiresInThroughCommand(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	config := []string{"--config", viper.ConfigFileUsed()}
	run := func(args ...string) error {
		_, err := captureCLIOutput(t, func() error {
			_, _, err := executeCommand(append(args, config...)...)
			return err
		})
		return err
	}
	name := "CLI expires-in " + uuid.NewString()
	t.Cleanup(func() {
		_, err := database.Exec("DELETE FROM api_keys WHERE name = $1", name)
		assert.NoError(t, err)
	})
	stored := func() (n int) {
		require.NoError(t, database.Get(&n, "SELECT COUNT(*) FROM api_keys WHERE name = $1", name))
		return n
	}

	require.ErrorContains(t, run("apikeys", "create", "--name", name, "--expires-in="), emptyExpiresInError)
	assert.Zero(t, stored(), "no key is stored with an empty expiration")

	require.NoError(t, run("apikeys", "create", "--name", name))
	assert.Equal(t, 1, stored())

	key, _ := createCLITestKey(t, database, "expires-in update")
	require.NoError(t, run("apikeys", "update", key.ID, "--expires-in", "30d"))
	before := readCLITestKey(t, database, key.ID)
	require.NotNil(t, before.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(30*testDay), *before.ExpiresAt, time.Minute)

	require.ErrorContains(t,
		run("apikeys", "update", key.ID, "--notes", "must not be stored", "--expires-in="), emptyExpiresInError)
	after := readCLITestKey(t, database, key.ID)
	assert.Equal(t, before.Notes, after.Notes)
	assert.Equal(t, before.ExpiresAt, after.ExpiresAt)

	require.NoError(t, run("apikeys", "update", key.ID, "--notes", "stored"))
	after = readCLITestKey(t, database, key.ID)
	assert.Equal(t, "stored", after.Notes)
	assert.Equal(t, before.ExpiresAt, after.ExpiresAt, "an omitted flag keeps the expiry")

	require.NoError(t, run("apikeys", "update", key.ID, "--expires-in", "never"))
	assert.Nil(t, readCLITestKey(t, database, key.ID).ExpiresAt)
}
