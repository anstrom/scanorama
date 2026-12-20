//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalDiscoveryObservationScope(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDiscoveryRepository(f.database)
	first, other := f.startRun(t), f.overlappingRun(t)
	f.exec(t, "UPDATE discovery_jobs SET method='arp' WHERE id=$1", first)
	h := DiscoveredHost{RunID: first, ObservedAt: f.now(t), Status: HostStatusUp, Method: "arp",
		IPAddress: discoveryInventoryIP, MACAddress: discoveryInventoryMAC}
	require.NoError(t, repo.InsertDiscoveredHost(f.ctx, &h))
	h.RunID, h.Method, h.MACAddress = other, "ping", ""
	require.NoError(t, repo.UpdateDiscoveredHost(f.ctx, &h))
	f.exec(t, "DELETE FROM discovery_jobs WHERE id=$1", first)
	f.exec(t, "DELETE FROM networks WHERE id=$1", f.network)
	var n int
	require.NoError(t, f.database.GetContext(f.ctx, &n, `SELECT count(*) FROM host_observations
        WHERE run_id=$1 AND observed_network_id=$2 AND observed_network=$3 AND discovery_method='arp'
        AND observed_mac=$4 AND created_host`, first, f.network, discoveryInventoryCIDR, discoveryInventoryMAC))
	assert.Equal(t, 1, n)
	require.NoError(t, f.database.GetContext(f.ctx, &n, `SELECT count(*) FROM host_observations o
        JOIN discovery_jobs j ON j.id=o.run_id WHERE run_id=$1 AND observed_network_id=j.network_id
        AND observed_network='198.51.100.0/25' AND discovery_method='ping' AND observed_mac IS NULL`, other))
	assert.Equal(t, 1, n)
}

func TestLocalDiscoveryUnknownScope(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDiscoveryRepository(f.database)
	run := inventoryExec(t, f.database, `INSERT INTO discovery_jobs (network,method,status)
        VALUES ('198.51.100.10/32','icmp','running') RETURNING id`)
	h := DiscoveredHost{RunID: run, ObservedAt: f.now(t), Status: HostStatusUp, Method: "icmp",
		IPAddress: discoveryInventoryIP}
	require.NoError(t, repo.InsertDiscoveredHost(f.ctx, &h))
	h.IPAddress = discoveryInventoryNewIP // outside the original job
	require.NoError(t, repo.InsertDiscoveredHost(f.ctx, &h))
	h.RunID = uuid.New() // missing job
	require.NoError(t, repo.UpdateDiscoveredHost(f.ctx, &h))
	h.RunID, h.Method = f.startRun(t), "arp" // different method
	require.NoError(t, repo.UpdateDiscoveredHost(f.ctx, &h))
	var adHoc, unknown int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT
        count(*) FILTER (WHERE observed_network_id IS NULL AND observed_network='198.51.100.10/32'
            AND discovery_method='icmp' AND observed_ip=$1),
        count(*) FILTER (WHERE observed_network_id IS NULL AND observed_network IS NULL
            AND discovery_method IS NULL AND observed_ip=$2)
        FROM host_observations`, discoveryInventoryIP, discoveryInventoryNewIP).Scan(&adHoc, &unknown))
	assert.Equal(t, 1, adHoc)
	assert.Equal(t, 3, unknown)
}
