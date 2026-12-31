//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration024_PreservesARPAndRecordsInterfaceSource(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "024_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}
	const ip = "192.0.2.43"
	const mac = "bc:24:11:00:53:01"
	f.exec(`INSERT INTO hosts (ip_address, status, mac_address, mac_source) VALUES ($1, 'up', $2, 'arp')`, ip, mac)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	source := func() string {
		var got string
		require.NoError(t, database.GetContext(ctx, &got, "SELECT mac_source FROM hosts WHERE ip_address=$1", ip))
		return got
	}
	assert.Equal(t, MACSourceARP, source())

	repo := NewHostRepository(database)
	address := IPAddr{IP: net.ParseIP(ip)}
	_, err := repo.WithLocalInterfaceMAC().UpsertForScan(ctx, address, HostStatusUp, "", mac, time.Now())
	require.NoError(t, err)
	assert.Equal(t, MACSourceInterface, source())

	discovery := NewDiscoveryRepository(database)
	sighting := &DiscoveredHost{IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac}
	outcome, err := discovery.RecordDiscoveredHost(ctx, sighting, "", nil, false)
	require.NoError(t, err)
	assert.False(t, outcome.RecordedConflict)
	assert.Equal(t, MACSourceInterface, source())

	sighting.LocalInterfaceMAC = true
	sighting.MACAddress = "bc:24:11:00:53:02"
	outcome, err = discovery.RecordDiscoveredHost(ctx, sighting, "", nil, false)
	require.NoError(t, err)
	assert.True(t, outcome.RecordedConflict)
	var conflictSource string
	require.NoError(t, database.GetContext(ctx, &conflictSource,
		"SELECT mac_source FROM host_mac_conflicts WHERE reported_mac=$1", sighting.MACAddress))
	assert.Equal(t, MACSourceInterface, conflictSource)
}
