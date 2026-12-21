//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func vipTestHost(t *testing.T, database *DB, ip, hostname, mac string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx, `
		INSERT INTO hosts (ip_address, hostname, mac_address, status)
		VALUES ($1, $2, $3, 'up') RETURNING id`, ip, hostname, mac).Scan(&id))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", id) })
	require.NoError(t, upsertHostKnownMAC(ctx, database, id, mac))
	return id
}

func TestVIPFailover(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	discovery := NewDiscoveryRepository(database)
	const (
		ip     = "192.0.2.201"
		macA   = "00:11:22:33:45:01"
		macB   = "00:11:22:33:45:02"
		subnet = "192.0.2.0/24"
	)
	id := vipTestHost(t, database, ip, "cluster", macA)
	node := vipTestHost(t, database, "192.0.2.202", "node-a", macA)
	nodeB := vipTestHost(t, database, "192.0.2.203", "node-b", macB)
	host, err := hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.False(t, host.IsVIP)
	assert.Contains(t, host.VIPHint, "MAC shared")
	dups, err := hosts.GetHostDuplicates(ctx, node)
	require.NoError(t, err)
	require.Len(t, dups, 1)
	assert.Equal(t, id, dups[0].HostID)

	sighting := &DiscoveredHost{IPAddress: ip, MACAddress: macB, Vendor: "Beta",
		Status: HostStatusUp, Method: DiscoveryMethodARP}
	out, err := discovery.RecordDiscoveredHost(ctx, sighting, subnet, nil, false)
	require.NoError(t, err)
	assert.True(t, out.RecordedConflict)
	host, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, macA, host.MACAddress.String())
	assert.Contains(t, host.VIPHint, "Multiple MACs")
	assert.False(t, host.IsVIP)

	flag, reason := true, "MetalLB"
	host, err = hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag, VIPReason: &reason})
	require.NoError(t, err)
	assert.True(t, host.IsVIP)
	assert.Equal(t, &reason, host.VIPReason)
	assert.Empty(t, host.VIPHint)
	conflicts, err := hosts.GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, conflicts)

	// Even a sighting eligible for a DHCP swap must leave both nodes alone.
	out, err = discovery.RecordDiscoveredHost(ctx, sighting, subnet, nil, true)
	require.NoError(t, err)
	assert.Empty(t, out)
	host, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, macB, host.MACAddress.String())
	assert.Equal(t, "Beta", *host.Vendor)
	var known []string
	const knownMACs = "SELECT mac_address::text FROM host_known_macs WHERE host_id = $1"
	require.NoError(t, database.SelectContext(ctx, &known, knownMACs, id))
	assert.NotContains(t, known, macB)
	conflicts, err = hosts.GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, conflicts)
	for _, source := range []uuid.UUID{node, id} {
		dups, err = hosts.GetHostDuplicates(ctx, source)
		require.NoError(t, err)
		assert.Empty(t, dups)
	}
	sighting.MACAddress, sighting.Vendor = macA, ""
	require.NoError(t, discovery.UpdateDiscoveredHost(ctx, sighting))
	host, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, host.Vendor)
	assert.Equal(t, macA, host.MACAddress.String())

	// Simulate a backing MAC retained by an earlier version before unflagging.
	require.NoError(t, upsertHostKnownMAC(ctx, database, id, macB))
	flag = false
	host, err = hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag})
	require.NoError(t, err)
	assert.False(t, host.IsVIP)
	require.NoError(t, database.SelectContext(ctx, &known, knownMACs, id))
	assert.Equal(t, []string{macA}, known)
	dups, err = hosts.GetHostDuplicates(ctx, nodeB)
	require.NoError(t, err)
	assert.Empty(t, dups)

	sighting.IPAddress, sighting.MACAddress = "192.0.2.210", macB
	out, err = discovery.RecordDiscoveredHost(ctx, sighting, subnet, nil, true)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.203", out.MovedFromIP)
	host, err = hosts.GetHost(ctx, nodeB)
	require.NoError(t, err)
	assert.Equal(t, sighting.IPAddress, host.IPAddress.String())
}

func TestVIPDeviceAndDHCPMatching(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	devices := NewDeviceRepository(database)
	const mac = "00:11:22:33:45:04"
	id := vipTestHost(t, database, "192.0.2.204", "cluster", mac)
	device, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: "cluster node"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = devices.DeleteDevice(ctx, device.ID) })
	require.NoError(t, devices.UpsertSuggestion(ctx, id, device.ID, 80, "shared MAC"))
	suggestions, err := devices.GetSuggestionsForDiscovery(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	flag := true
	_, err = hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag})
	require.NoError(t, err)
	err = devices.AcceptSuggestion(ctx, suggestions[0].ID)
	require.True(t, errors.IsConflict(err), "unexpected error: %v", err)
	err = devices.AcceptSuggestion(ctx, suggestions[0].ID)
	require.True(t, errors.IsNotFound(err), "VIP suggestion should be consumed: %v", err)
	require.NoError(t, devices.UpsertKnownMAC(ctx, device.ID, id))
	known, err := devices.listKnownMACs(ctx, device.ID)
	require.NoError(t, err)
	assert.Empty(t, known)

	sighting := &DiscoveredHost{IPAddress: "192.0.2.205", MACAddress: mac,
		Status: HostStatusUp, Method: DiscoveryMethodARP}
	out, err := NewDiscoveryRepository(database).RecordDiscoveredHost(ctx, sighting, "192.0.2.0/24", nil, true)
	require.NoError(t, err)
	require.True(t, out.Created)
	var node uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		"SELECT id FROM hosts WHERE ip_address = $1", sighting.IPAddress).Scan(&node))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", node) })
	require.NoError(t, devices.UpsertKnownMAC(ctx, device.ID, node))
	match, err := devices.FindDeviceByMAC(ctx, node)
	require.NoError(t, err)
	require.NotNil(t, match)
	assert.Equal(t, device.ID, match.ID)
	match, err = devices.FindDeviceByMAC(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, match)
	host, err := hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, host.DeviceID)
	assert.Equal(t, "192.0.2.204", host.IPAddress.String())

	require.NoError(t, devices.UpsertSuggestion(ctx, node, device.ID, 80, "shared MAC"))
	suggestions, err = devices.GetSuggestionsForDiscovery(ctx, []uuid.UUID{node})
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	require.NoError(t, devices.AcceptSuggestion(ctx, suggestions[0].ID))
	host, err = hosts.GetHost(ctx, node)
	require.NoError(t, err)
	assert.Equal(t, &device.ID, host.DeviceID)
}

func TestVIPHintsRequireActivePeers(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	const macA, macB = "00:11:22:33:45:06", "00:11:22:33:45:07"
	id := vipTestHost(t, database, "192.0.2.206", "Service.", macA)
	vipTestHost(t, database, "192.0.2.207", "service", macA)
	require.NoError(t, upsertHostKnownMAC(ctx, database, id, macB))
	host, err := hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, host.VIPHint, "same DNS name and only one MAC attributable to a peer")

	node := vipTestHost(t, database, "192.0.2.208", "node-b", "00:11:22:33:45:08")
	require.NoError(t, upsertHostKnownMAC(ctx, database, node, macB))
	host, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Contains(t, host.VIPHint, "Multiple MACs")

	_, err = database.ExecContext(ctx, "UPDATE hosts SET status = 'down' WHERE id = $1", node)
	require.NoError(t, err)
	host, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, host.VIPHint)

	router := vipTestHost(t, database, "192.0.2.209", "gateway", "00:00:5e:00:01:01")
	host, err = hosts.GetHost(ctx, router)
	require.NoError(t, err)
	assert.Equal(t, "Virtual MAC prefix (VRRP/CARP)", host.VIPHint)
	assert.False(t, host.IsVIP)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_vacated = TRUE WHERE id = $1", router)
	require.NoError(t, err)
	host, err = hosts.GetHost(ctx, router)
	require.NoError(t, err)
	assert.Empty(t, host.VIPHint)
}

func TestVIPCleanupOnlyOnTransition(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	id := vipTestHost(t, database, "192.0.2.211", "multi", "00:11:22:33:45:11")
	require.NoError(t, upsertHostKnownMAC(ctx, database, id, "00:11:22:33:45:12"))

	const countMACs = "SELECT count(*) FROM host_known_macs WHERE host_id = $1"
	var count int
	flag := false
	_, err := hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag})
	require.NoError(t, err)
	require.NoError(t, database.GetContext(ctx, &count, countMACs, id))
	assert.Equal(t, 2, count, "ordinary edits must preserve known interfaces")

	flag = true
	_, err = hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag})
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET mac_address = NULL WHERE id = $1", id)
	require.NoError(t, err)
	flag = false
	_, err = hosts.UpdateHost(ctx, id, UpdateHostInput{IsVIP: &flag})
	require.NoError(t, err)
	require.NoError(t, database.GetContext(ctx, &count, countMACs, id))
	assert.Zero(t, count, "without a current MAC all previous MACs are stale")
}

func TestVIPRouterARPFailover(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	const ip = "192.0.2.211"
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		"INSERT INTO hosts (ip_address, status, is_vip) VALUES ($1, 'up', TRUE) RETURNING id", ip).Scan(&id))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", id) })

	for _, node := range []struct{ mac, vendor string }{
		{"00:11:22:33:45:11", "Alpha"},
		{"00:11:22:33:45:12", "Beta"},
		{"00:11:22:33:45:13", ""},
	} {
		outcome, err := hosts.SetRouterARPMAC(ctx, id, ip, node.mac, node.vendor)
		require.NoError(t, err)
		require.Equal(t, RouterARPStored, outcome)
		host, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, host.MACAddress)
		assert.Equal(t, node.mac, host.MACAddress.String())
		if node.vendor == "" {
			assert.Nil(t, host.Vendor)
		} else {
			assert.Equal(t, &node.vendor, host.Vendor)
		}
		require.NotNil(t, host.MACSource)
		assert.Equal(t, MACSourceRouterARP, *host.MACSource)
	}
	conflicts, err := hosts.GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, conflicts)
	var known int
	require.NoError(t, database.GetContext(ctx, &known, "SELECT COUNT(*) FROM host_known_macs WHERE host_id = $1", id))
	assert.Zero(t, known)
}
