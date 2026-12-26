package scanning

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// #1907: discovery_count counts sightings by discovery, so storing scan
// results leaves it alone, whether or not the scan detected an OS.
func TestStoreHostResults_LeavesDiscoveryCount(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	const ip = "10.48.71.1"
	cleanupHost(t, database, ip)
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")

	scan := func(host Host) {
		t.Helper()
		host.Address, host.Status = ip, db.HostStatusUp
		_, _, err := storeHostResults(ctx, database, jobID, []Host{host})
		require.NoError(t, err)
	}
	requireCount := func(want int, msg string) {
		t.Helper()
		var got int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT discovery_count FROM hosts WHERE ip_address = $1::inet`, ip).Scan(&got))
		assert.Equal(t, want, got, msg)
	}
	ports := Host{Ports: []Port{{Number: 22, Protocol: "tcp", State: "open"}}}
	detected := Host{OSName: "Linux 6.1", OSFamily: "Linux", OSAccuracy: 95, OSMethod: osMethodNmap}

	scan(detected)
	requireCount(0, "a host only scans have seen")

	discovery := db.NewDiscoveryRepository(database)
	for range 2 {
		require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &db.DiscoveredHost{
			IPAddress: ip, Status: db.HostStatusUp, Method: db.DiscoveryMethodPing,
		}))
	}
	requireCount(2, "two sightings by discovery")

	scan(ports)
	requireCount(2, "a port scan")
	scan(detected)
	requireCount(2, "a scan that detects an OS")
}
