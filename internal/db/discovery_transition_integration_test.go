//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Concurrent positive updates both observe the host but only one changes
// its status. The losing update must see the winner's committed status.
func TestDiscoveryTransitionConcurrentUpdates(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	id := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address,status,mac_address)
		VALUES ($1,'gone',$2) RETURNING id`, discoveryInventoryIP, discoveryInventoryMAC)
	server := NewDiscoveryRepository(f.database)
	local := DiscoveredHost{RunID: uuid.New(), ObservedAt: f.now(t), Status: HostStatusUp,
		IPAddress: discoveryInventoryIP, Method: "tcp", MACAddress: discoveryInventoryMAC}
	remote := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryMAC)
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		done <- server.UpdateDiscoveredHost(f.ctx, &local)
	}()
	go func() {
		<-start
		_, err := f.repo.RecordDiscoveryInventory(f.ctx, remote)
		done <- err
	}()
	close(start)
	assert.NoError(t, <-done)
	assert.NoError(t, <-done)

	var total, changes int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT count(*),
		count(*) FILTER (WHERE discovery_status_from='gone')
		FROM host_observations WHERE host_id=$1 AND observed_mac=$2 AND observation_kind='discovery'`,
		id, discoveryInventoryMAC).Scan(&total, &changes))
	assert.Equal(t, 2, total)
	assert.Equal(t, 1, changes)
}

func TestDiscoveryTransitionLocalReplay(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	server := NewDiscoveryRepository(f.database)
	h := DiscoveredHost{RunID: uuid.New(), ObservedAt: f.now(t), Status: HostStatusUp,
		IPAddress: discoveryInventoryIP, Method: "ping", MACAddress: "02-00-00-00-01-11"}
	require.NoError(t, server.InsertDiscoveredHost(f.ctx, &h))
	f.exec(t, "UPDATE hosts SET status='down'")
	h.RunID = uuid.New()
	h.MACAddress = ""
	require.NoError(t, server.UpdateDiscoveredHost(f.ctx, &h))
	f.exec(t, "UPDATE hosts SET status='unknown'")
	h.MACAddress = discoveryInventoryOther
	require.NoError(t, server.UpdateDiscoveredHost(f.ctx, &h))
	var created, changed int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT
		count(*) FILTER (WHERE created_host AND observed_mac=$1 AND discovery_status_from IS NULL),
		count(*) FILTER (WHERE run_id=$2 AND observed_mac IS NULL AND discovery_status_from='down')
		FROM host_observations`, discoveryInventoryMAC, h.RunID).Scan(&created, &changed))
	assert.Equal(t, 1, created)
	assert.Equal(t, 1, changed)
}
