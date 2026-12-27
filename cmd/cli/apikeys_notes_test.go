package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var unstorableNotes = map[string]string{"invalid UTF-8": "secret \xff", "NUL": "secret \x00"}

// The commands refuse the notes before they connect to a database.
func TestAPIKeysRefuseUnstorableNotes(t *testing.T) {
	for label, notes := range unstorableNotes {
		t.Run(label, func(t *testing.T) {
			setAPIKeyUpdateFlags(t, "CLI notes", notes)

			createErr := executeCreateAPIKey()
			updateErr := executeUpdateAPIKey("12345678-1234-1234-1234-123456789abc", false)

			for _, err := range []error{createErr, updateErr} {
				require.ErrorContains(t, err, "invalid key notes")
				assert.NotContains(t, err.Error(), "secret")
			}
		})
	}
}

func TestExecuteAPIKeyMultilineNotes(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, _ := createCLITestKey(t, database, "multiline notes")

	const notes = "first line\nsecond line"
	setAPIKeyUpdateFlags(t, "", notes)
	_, err := captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, false) })
	require.NoError(t, err)
	assert.Equal(t, notes, readCLITestKey(t, database, key.ID).Notes)
}
