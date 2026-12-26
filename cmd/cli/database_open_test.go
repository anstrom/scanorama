package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// db.Connect opens the database without its migrations. A command that reads or
// writes inventory must use db.ConnectAndMigrate: before migration 084, stored
// host tags are not in the form the repositories compare with.
func TestOnlyKnownCommandsOpenAnUnmigratedDatabase(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	var found []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		require.NoError(t, err)
		if strings.Contains(string(source), "db.Connect(") {
			found = append(found, file)
		}
	}
	// API keys only, a connection check before the daemon starts, and the
	// maintenance database.
	assert.Equal(t, []string{"apikeys.go", "daemon.go", "setup.go"}, found)
}
