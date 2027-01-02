package cli

import (
	"strings"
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
			updateErr := executeUpdateAPIKey("12345678-1234-1234-1234-123456789abc", false, false)

			for _, err := range []error{createErr, updateErr} {
				require.ErrorContains(t, err, "invalid key notes")
				assert.NotContains(t, err.Error(), "secret")
			}
		})
	}
}

func TestExecuteAPIKeyStorageErrorNamesStepOnce(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, _ := createCLITestKey(t, database, "storage error")
	// The trigger fails writes of these notes only: other tests share the table.
	const notes = "CLI storage failure"
	for _, statement := range []string{
		`CREATE OR REPLACE FUNCTION cli_fail_api_key_write() RETURNS trigger LANGUAGE plpgsql
		 AS $$ BEGIN RAISE EXCEPTION 'write refused'; END $$`,
		`CREATE TRIGGER cli_fail_api_key_write BEFORE INSERT OR UPDATE ON api_keys FOR EACH ROW
		 WHEN (NEW.notes = 'CLI storage failure') EXECUTE FUNCTION cli_fail_api_key_write()`,
	} {
		_, err := database.Exec(statement)
		require.NoError(t, err)
	}
	t.Cleanup(func() { _, _ = database.Exec("DROP FUNCTION cli_fail_api_key_write() CASCADE") })

	setAPIKeyUpdateFlags(t, "CLI storage error", notes)
	for step, run := range map[string]func() error{
		"failed to store API key":  executeCreateAPIKey,
		"failed to update API key": func() error { return executeUpdateAPIKey(key.ID, false, false) },
	} {
		err := run()
		require.ErrorContains(t, err, "write refused")
		assert.Equal(t, 1, strings.Count(err.Error(), step), err.Error())
	}
}

func TestExecuteAPIKeyMultilineNotes(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, _ := createCLITestKey(t, database, "multiline notes")

	const notes = "first line\nsecond line"
	setAPIKeyUpdateFlags(t, "", notes)
	_, err := captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, false, false) })
	require.NoError(t, err)
	assert.Equal(t, notes, readCLITestKey(t, database, key.ID).Notes)
}
