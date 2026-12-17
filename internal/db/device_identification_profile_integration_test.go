//go:build integration

package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// TestDeviceIdentificationProfileMigration pins the built-in profile seeded
// by migration 056 (#1415).
func TestDeviceIdentificationProfileMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	p, err := NewProfileRepository(database).GetProfile(ctx, DeviceIdentificationProfileID)
	require.NoError(t, err)
	assert.Equal(t, "Device identification", p.Name)
	assert.True(t, p.BuiltIn)
	assert.Empty(t, p.OSFamily, "no OS family: it applies to any host")
	assert.Equal(t, devicetype.IdentificationPortSpec(), p.Ports)
	assert.Equal(t, "syn", p.ScanType, "the UDP ports need a SYN-capable scan")
	assert.Equal(t, "polite", p.Timing)
	assert.Equal(t, []string{"http-title"}, []string(p.Scripts))
	assert.Equal(t, 0, p.Priority, "below Generic, so it is never picked as a best-match profile")

	var opts map[string]any
	require.NoError(t, json.Unmarshal(p.Options, &opts))
	assert.Equal(t, false, opts["os_detection"])
	assert.Equal(t, true, opts["service_detection"])
}
