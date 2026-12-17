package db

import (
	"strconv"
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

// TestGenericProfile_IdentificationPortsHaveRules checks that every TCP port
// migration 056 gives Generic beyond its old list is one the classifier
// scores, and that 37777 (Dahua, in the ephemeral range) stays out.
func TestGenericProfile_IdentificationPortsHaveRules(t *testing.T) {
	content, err := migrationFiles.ReadFile(deviceIdentificationMigration)
	require.NoError(t, err)
	var generic string
	for _, line := range strings.Split(string(content), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "SET    ports = 'T:"); ok {
			generic, _, _ = strings.Cut(v, ",U:")
		}
	}
	require.NotEmpty(t, generic, "Generic's new port list")

	old := map[string]bool{}
	for _, p := range strings.Split("21,22,23,25,53,80,110,143,443,445,3389,8080,8443", ",") {
		old[p] = true
	}
	scored := map[string]bool{}
	for _, p := range devicetype.IdentificationPorts() {
		scored[strconv.Itoa(p.Number)+"/"+p.Protocol] = true
	}
	added := 0
	for _, port := range strings.Split(generic, ",") {
		assert.NotEqual(t, "37777", port, "37777 stays out of Generic")
		if old[port] {
			continue
		}
		added++
		assert.True(t, scored[port+"/tcp"], "%s/tcp has no port rule", port)
	}
	assert.Equal(t, 13, added)
}
