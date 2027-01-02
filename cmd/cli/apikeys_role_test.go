package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

func TestAPIKeyRoleFlags(t *testing.T) {
	assert.Equal(t, auth.RoleAdmin, apiKeysCreateCmd.Flags().Lookup("role").DefValue)
	assert.Equal(t, "", apiKeysUpdateCmd.Flags().Lookup("role").DefValue)
	before := apiKeyUpdateRole
	t.Cleanup(func() { apiKeyUpdateRole = before })

	for _, role := range []string{auth.RoleAdmin, auth.RoleOperator, auth.RoleReadonly} {
		apiKeyUpdateRole = role
		updates, err := apiKeyUpdates(false, true)
		require.NoError(t, err)
		assert.Equal(t, role, updates["role"])
	}
	for _, role := range []string{"", "unknown"} {
		apiKeyUpdateRole = role
		_, err := apiKeyUpdates(false, true)
		require.ErrorContains(t, err, "role must be")
	}
}

func TestCLIUpdatesAPIKeyRole(t *testing.T) {
	database := useAPIKeyTestDatabase(t)
	key, _ := createCLITestKey(t, database, "role update")
	apiKeyUpdateRole = auth.RoleOperator
	out, err := captureCLIOutput(t, func() error { return executeUpdateAPIKey(key.ID, false, true) })
	require.NoError(t, err)
	assert.Contains(t, out, "Role: operator")
	assert.Equal(t, auth.RoleOperator, readCLITestKey(t, database, key.ID).Role)
	out, err = captureCLIOutput(t, func() error { return executeShowAPIKey(key.ID) })
	require.NoError(t, err)
	assert.Contains(t, out, "Role: operator")
}
