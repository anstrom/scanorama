package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const apiTestConfig = `
database:
  host: localhost
  username: u
  database: d
api:
  port: 7391
`

// useConfigFlag sets --config to path ("" = not given) and applies it the way
// a command run does, without setting up logging.
func useConfigFlag(t *testing.T, path string) {
	t.Helper()
	orig := cfgFile
	t.Cleanup(func() { cfgFile = orig; viper.Reset() })
	viper.Reset()
	cfgFile = path
	if path != "" {
		viper.SetConfigFile(path)
	}
}

func TestLoadAndValidateConfig_DefaultsToWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("config.yaml", []byte(apiTestConfig), 0o600))
	useConfigFlag(t, "")

	cfg, err := loadAndValidateConfig(apiCmd)

	require.NoError(t, err)
	assert.Equal(t, 7391, cfg.API.Port)
}

func TestLoadAndValidateConfig_ConfigFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "other.yaml")
	require.NoError(t, os.WriteFile(path, []byte(apiTestConfig), 0o600))
	useConfigFlag(t, path)

	cfg, err := loadAndValidateConfig(apiCmd)

	require.NoError(t, err)
	assert.Equal(t, 7391, cfg.API.Port)
}

func TestLoadAndValidateConfig_NoConfigFile(t *testing.T) {
	t.Chdir(t.TempDir())
	useConfigFlag(t, "")

	_, err := loadAndValidateConfig(apiCmd)

	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestPrintAPIEndpointsListsOnlyRegisteredWebSockets(t *testing.T) {
	previous := verbose
	verbose = true
	t.Cleanup(func() { verbose = previous })

	output := captureStdout(t, printAPIEndpoints)
	assert.Contains(t, output, "/api/v1/ws/scans")
	assert.NotContains(t, output, "/api/v1/ws/discovery")
}
