package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

const deviceIdentificationMigration = "056_device_identification_profile.sql"

// migrationPortSpec returns the one-line 'T:...' port list in a migration.
func migrationPortSpec(t *testing.T, file string) string {
	t.Helper()
	content, err := migrationFiles.ReadFile(file)
	require.NoError(t, err)
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "'T:") {
			return strings.TrimSuffix(strings.TrimSuffix(line, ","), "'")[1:]
		}
	}
	t.Fatalf("no 'T:...' port list in %s", file)
	return ""
}

// TestDeviceIdentificationProfile_PortsMatchClassifier fails when the
// classifier's identification ports change without the built-in profile:
// add a migration that updates the device-identification profile's ports
// (and point this test at it).
func TestDeviceIdentificationProfile_PortsMatchClassifier(t *testing.T) {
	assert.Equal(t, devicetype.IdentificationPortSpec(), migrationPortSpec(t, deviceIdentificationMigration))
}

func TestDeviceIdentificationProfile_SeedsTheProfileID(t *testing.T) {
	content, err := migrationFiles.ReadFile(deviceIdentificationMigration)
	require.NoError(t, err)
	assert.Contains(t, string(content), "'"+DeviceIdentificationProfileID+"'")
}
