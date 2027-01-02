package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

func setAPIKeyUpdateFlags(t *testing.T, name, notes string) {
	t.Helper()
	oldName, oldNotes, oldExpiresIn := apiKeyName, apiKeyNotes, apiKeyExpiresIn
	t.Cleanup(func() { apiKeyName, apiKeyNotes, apiKeyExpiresIn = oldName, oldNotes, oldExpiresIn })
	apiKeyName, apiKeyNotes, apiKeyExpiresIn = name, notes, ""
}

func TestAPIKeyUpdatesName(t *testing.T) {
	for label, name := range map[string]string{
		"too long":          strings.Repeat("ø", auth.MaxAPIKeyNameLength+1),
		"invalid UTF-8":     "CLI \xff",
		"control character": "CLI\nname",
		"C1 control":        "CLI\u0085name",
		"bidi override":     "CLI\u202ename",
		"bidi isolate":      "CLI\u2066name",
	} {
		t.Run(label, func(t *testing.T) {
			setAPIKeyUpdateFlags(t, name, "notes")
			updates, err := apiKeyUpdates(true, false)
			require.ErrorContains(t, err, "invalid key name")
			assert.Nil(t, updates)
		})
	}

	t.Run("longest name", func(t *testing.T) {
		name := strings.Repeat("ø", auth.MaxAPIKeyNameLength)
		setAPIKeyUpdateFlags(t, name, "")
		updates, err := apiKeyUpdates(true, false)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"name": name}, updates)
	})

	t.Run("omitted name", func(t *testing.T) {
		setAPIKeyUpdateFlags(t, "", "notes")
		updates, err := apiKeyUpdates(false, false)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"notes": "notes"}, updates)
	})
}

func TestExecuteUpdateAPIKeyInvalidName(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, _ := createCLITestKey(t, database, "update name")

	setAPIKeyUpdateFlags(t, "CLI\nname", "must not be stored")
	output, err := captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, true, false) })
	require.ErrorContains(t, err, "invalid key name")
	assert.Empty(t, output)

	got := readCLITestKey(t, database, key.ID)
	assert.Equal(t, key.Name, got.Name)
	assert.Empty(t, got.Notes)
}

func TestAPIKeyUpdateEmptyName(t *testing.T) {
	for label, args := range map[string][]string{
		"empty argument":        {"--name", ""},
		"empty with notes":      {"--name=", "--notes", "must not be stored"},
		"empty with expiration": {"--name", "", "--expires-in", "30d"},
	} {
		t.Run(label, func(t *testing.T) {
			t.Cleanup(resetFlags)
			require.NoError(t, apiKeysUpdateCmd.ParseFlags(args))
			updates, err := apiKeyUpdates(apiKeysUpdateCmd.Flags().Changed("name"), false)
			require.ErrorContains(t, err, "invalid key name: key name cannot be empty")
			assert.Nil(t, updates)
		})
	}
}
