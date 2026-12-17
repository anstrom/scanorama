// Package db — integration tests for host device type storage.
// These tests require a running Postgres instance and will be skipped
// automatically in short mode or when no database is reachable.

package db

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// TestHostRepository_DeviceType_RoundTrip covers inference, the manual
// override, the classifier skipping manual hosts, clearing the override, and
// the list filter.
func TestHostRepository_DeviceType_RoundTrip(t *testing.T) {
	db := connectTestDB(t)

	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.41"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	vendor := "Synology Incorporated"
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID: uuid.New(), IPAddress: ip, Status: HostStatusUp, Vendor: &vendor,
	}))
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)

	unclassified, err := repo.ListUnclassifiedHostIDs(ctx, 1000)
	require.NoError(t, err)
	assert.Contains(t, unclassified, stored.ID, "a new host is unclassified")

	// Inference.
	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err := repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	require.NotNil(t, got.DeviceType)
	assert.Equal(t, "nas", *got.DeviceType)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)
	require.NotNil(t, got.DeviceTypeConfidence)
	assert.GreaterOrEqual(t, *got.DeviceTypeConfidence, devicetype.Threshold)
	var evidence []map[string]any
	require.NoError(t, json.Unmarshal(got.DeviceTypeEvidence, &evidence))
	require.Len(t, evidence, 1)
	assert.Equal(t, "vendor", evidence[0]["source"])
	assert.Equal(t, vendor, evidence[0]["detail"])

	// Manual override, and inference leaves it alone.
	camera := devicetype.Camera
	got, err = repo.SetManualDeviceType(ctx, stored.ID, &camera)
	require.NoError(t, err)
	assert.Equal(t, "camera", *got.DeviceType)
	assert.Equal(t, "manual", *got.DeviceTypeSource)
	assert.Nil(t, got.DeviceTypeConfidence)
	assert.Nil(t, got.DeviceTypeEvidence, "a manual type has no evidence")

	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "camera", *got.DeviceType, "inference must not overwrite a manual type")

	// List filter sees the manual type.
	listed, _, err := repo.ListHosts(ctx, &HostFilters{DeviceType: "camera", Search: ipStr}, 0, 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "camera", *listed[0].DeviceType)

	// Clearing hands the host back to the classifier.
	got, err = repo.SetManualDeviceType(ctx, stored.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, "nas", *got.DeviceType)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)

	// The CHECK constraint rejects types outside the fixed set.
	_, err = db.ExecContext(ctx, `UPDATE hosts SET device_type = 'toaster' WHERE id = $1`, stored.ID)
	assert.Error(t, err)
}
