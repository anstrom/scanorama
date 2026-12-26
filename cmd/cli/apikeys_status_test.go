package cli

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

func TestDisplayAPIKeysTableShowsStatus(t *testing.T) {
	past := time.Now().UTC().Add(-time.Hour)

	output, err := captureCLIOutput(t, func() error {
		displayAPIKeysTable([]auth.APIKeyInfo{{ID: "key-1", Name: "cleaned-up", ExpiresAt: &past}})
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, output, "Expired")
	assert.NotContains(t, output, "Revoked")

	output, err = captureCLIOutput(t, func() error {
		displayAPIKeysTable([]auth.APIKeyInfo{{ID: "key-1", Name: "ended", ExpiresAt: &past, RevokedAt: &past}})
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, output, "Revoked")
	assert.NotContains(t, output, "Expired")
}

func TestDisplayAPIKeysJSONStatus(t *testing.T) {
	past := time.Now().UTC().Add(-time.Hour)
	output, err := captureCLIOutput(t, func() error {
		displayAPIKeysJSON([]auth.APIKeyInfo{
			{ID: "a", IsActive: true},
			{ID: "b", ExpiresAt: &past},
			{ID: "c", ExpiresAt: &past, RevokedAt: &past},
			{ID: "d"},
		})
		return nil
	})
	require.NoError(t, err)

	var raw struct {
		Keys []map[string]any `json:"api_keys"`
	}
	require.NoError(t, json.Unmarshal([]byte(output), &raw))
	require.Len(t, raw.Keys, 4)
	for i, status := range []string{"active", "expired", "revoked", "inactive"} {
		assert.Equal(t, status, raw.Keys[i]["status"])
		assert.Contains(t, raw.Keys[i], "is_active")
	}
	assert.Contains(t, raw.Keys[2], "revoked_at")
	assert.NotContains(t, raw.Keys[1], "revoked_at")
}

func TestDisplayAPIKeysJSONWithoutKeys(t *testing.T) {
	output, err := captureCLIOutput(t, func() error {
		displayAPIKeysJSON(nil)
		return nil
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"api_keys": [], "count": 0}`, output)
}

func TestExecuteRevokeAPIKeyRecordsRevocationOnce(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	apiKeyForce = true

	for name, prepare := range map[string]func(id string){
		"active":  func(string) {},
		"expired": func(id string) { expireCLITestKey(t, database, id) },
		"cleaned up": func(id string) {
			expireCLITestKey(t, database, id)
			_, err := database.Exec("UPDATE api_keys SET is_active = false WHERE id = $1", id)
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			key, _ := createCLITestKey(t, database, "revoke "+name)
			prepare(key.ID)

			output, err := captureCLIOutput(t, func() error { return executeRevokeAPIKey(key.ID) })
			require.NoError(t, err)
			assert.Contains(t, output, "has been revoked")
			revoked := readCLITestKey(t, database, key.ID)
			assert.False(t, revoked.IsActive)
			require.NotNil(t, revoked.RevokedAt)

			output, err = captureCLIOutput(t, func() error { return executeShowAPIKey(key.ID) })
			require.NoError(t, err)
			assert.Contains(t, output, "Status: Revoked")

			// Without --force it would ask first; it must not get that far.
			apiKeyForce = false
			defer func() { apiKeyForce = true }()
			output, err = captureCLIOutput(t, func() error { return executeRevokeAPIKey(key.ID) })
			require.NoError(t, err)
			assert.Contains(t, output, "is already revoked. Nothing was changed.")
			assert.NotContains(t, output, "Are you sure")
			assert.Equal(t, revoked, readCLITestKey(t, database, key.ID))
		})
	}
}
