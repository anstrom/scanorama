package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// useAPIKeyTestDatabase points the apikeys commands at the test database and
// returns a connection to it. The flags are reset before and after the test.
func useAPIKeyTestDatabase(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database, cfg, err := helpers.ConnectToTestDatabase(context.Background())
	if err != nil {
		t.Skipf("database not available: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	t.Setenv("SCANORAMA_DB_HOST", cfg.Host)
	t.Setenv("SCANORAMA_DB_PORT", strconv.Itoa(cfg.Port))
	t.Setenv("SCANORAMA_DB_NAME", cfg.Database)
	t.Setenv("SCANORAMA_DB_USER", cfg.Username)
	t.Setenv("SCANORAMA_DB_PASSWORD", cfg.Password)
	t.Setenv("SCANORAMA_DB_SSLMODE", cfg.SSLMode)
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte("logging:\n  level: error\n"), 0o600))
	viper.Reset()
	viper.SetConfigFile(configFile)
	t.Cleanup(viper.Reset)

	resetFlags := func() {
		apiKeyName, apiKeyExpiresIn, apiKeyNotes = "", "", ""
		apiKeyShowExpired, apiKeyShowInactive, apiKeyForce = false, false, false
		apiKeyOutput = "table"
		apiKeyCreateRole, apiKeyUpdateRole = auth.RoleAdmin, ""
	}
	resetFlags()
	t.Cleanup(resetFlags)
	return database
}

// createCLITestKey stores a key and deletes it after the test. Tests of other
// packages use the same database and delete the keys named "Test...".
func createCLITestKey(t *testing.T, database *db.DB, name string) (key *auth.APIKeyInfo, secret string) {
	t.Helper()
	generated, err := auth.GenerateAPIKey("CLI "+name, auth.RoleAdmin)
	require.NoError(t, err)
	key, err = auth.NewAPIKeyRepository(database).CreateAPIKey(generated)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.Exec("DELETE FROM api_keys WHERE id = $1", key.ID) })
	return key, generated.Key
}

// expireCLITestKey moves the expiry of a key into the past.
func expireCLITestKey(t *testing.T, database *db.DB, id string) {
	t.Helper()
	_, err := database.Exec(`
		UPDATE api_keys SET created_at = NOW() - INTERVAL '2 days', expires_at = NOW() - INTERVAL '1 hour'
		WHERE id = $1`, id)
	require.NoError(t, err)
}

// captureCLIOutput returns what run prints to stdout, and its error.
func captureCLIOutput(t *testing.T, run func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()

	var output bytes.Buffer
	read := make(chan error, 1)
	go func() {
		_, err := output.ReadFrom(r)
		read <- err
	}()

	runErr := run()
	require.NoError(t, w.Close())
	require.NoError(t, <-read)
	return output.String(), runErr
}

func readCLITestKey(t *testing.T, database *db.DB, id string) *auth.APIKeyInfo {
	t.Helper()
	key, err := auth.NewAPIKeyRepository(database).FindAPIKeyByIdentifier(id)
	require.NoError(t, err)
	return key
}
