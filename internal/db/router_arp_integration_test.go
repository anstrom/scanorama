//go:build integration

package db

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRouterARP_Integration runs the router ARP statements against Postgres:
// the gateway round-trips through a network's insert and updates, candidates exclude locally seen
// MACs, a router MAC fills an empty host and records it as known, and a
// later local sighting takes the MAC over so the router no longer can.
func TestRouterARP_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	networks := NewNetworkRepository(database)
	hosts := NewHostRepository(database)
	discovery := NewDiscoveryRepository(database)

	network, err := networks.InsertNetwork(ctx, "router-arp-it-"+uuid.NewString()[:8],
		"100.64.251.0/24", "", "ping", true, true, "203.0.113.1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = networks.DeleteNetwork(ctx, network.ID) })
	require.NotNil(t, network.GatewayIP)
	assert.Equal(t, "203.0.113.1", network.GatewayIP.String())

	kept, err := networks.UpdateNetwork(ctx, network.ID, network.Name, "100.64.251.0/24", "renamed", "ping",
		true, true, nil)
	require.NoError(t, err)
	require.NotNil(t, kept.GatewayIP, "an update without a gateway keeps the stored one")
	assert.Equal(t, "203.0.113.1", kept.GatewayIP.String())

	listed, err := networks.ListGatewayNetworks(ctx, "100.64.250.0/23")
	require.NoError(t, err)
	assert.Contains(t, listed, GatewayNetwork{ID: network.ID, CIDR: "100.64.251.0/24", GatewayIP: "203.0.113.1"})
	all, err := networks.ListGatewayNetworks(ctx, "")
	require.NoError(t, err)
	assert.Contains(t, all, GatewayNetwork{ID: network.ID, CIDR: "100.64.251.0/24", GatewayIP: "203.0.113.1"})

	routed, local := uuid.New(), uuid.New()
	localMAC, err := net.ParseMAC("00:11:22:33:44:55")
	require.NoError(t, err)
	require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
		ID: routed, IPAddress: IPAddr{IP: net.ParseIP("100.64.251.10")}, Status: HostStatusUp,
	}))
	require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
		ID: local, IPAddress: IPAddr{IP: net.ParseIP("100.64.251.11")}, Status: HostStatusUp,
		MACAddress: &MACAddr{HardwareAddr: localMAC},
	}))
	t.Cleanup(func() {
		_, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = ANY($1::uuid[])",
			"{"+routed.String()+","+local.String()+"}")
	})

	candidates, err := hosts.ListRouterARPCandidates(ctx, "100.64.251.0/24")
	require.NoError(t, err)
	assert.Equal(t, []RouterARPCandidate{{ID: routed, IP: "100.64.251.10"}}, candidates,
		"a host with a locally seen MAC is not a candidate")

	outcome, err := hosts.SetRouterARPMAC(ctx, routed, "100.64.251.10", "bc:24:11:00:00:01",
		"Proxmox Server Solutions GmbH")
	require.NoError(t, err)
	assert.Equal(t, RouterARPStored, outcome)
	got, err := hosts.GetHost(ctx, routed)
	require.NoError(t, err)
	require.NotNil(t, got.MACAddress)
	assert.Equal(t, "bc:24:11:00:00:01", got.MACAddress.String())
	require.NotNil(t, got.MACSource)
	assert.Equal(t, MACSourceRouterARP, *got.MACSource)
	require.NotNil(t, got.Vendor)
	assert.Equal(t, "Proxmox Server Solutions GmbH", *got.Vendor)
	var known bool
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM host_known_macs WHERE host_id = $1 AND mac_address = 'bc:24:11:00:00:01')`,
		routed).Scan(&known))
	assert.True(t, known, "the router MAC is recorded among the host's known MACs")

	outcome, err = hosts.SetRouterARPMAC(ctx, routed, "100.64.251.10", "bc:24:11:00:00:01",
		"Proxmox Server Solutions GmbH")
	require.NoError(t, err)
	assert.Equal(t, RouterARPUnchanged, outcome, "the same MAC again changes nothing")

	outcome, err = hosts.SetRouterARPMAC(ctx, routed, "100.64.251.99", "bc:24:11:00:00:01", "")
	require.NoError(t, err)
	assert.Equal(t, RouterARPUnchanged, outcome, "a MAC read for another address is not applied")

	outcome, err = hosts.SetRouterARPMAC(ctx, local, "100.64.251.11", "bc:24:11:00:00:02", "")
	require.NoError(t, err)
	assert.Equal(t, RouterARPUnchanged, outcome, "a locally seen MAC is never replaced")

	// A local sighting of the routed host takes its MAC over.
	require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: "100.64.251.10", Status: HostStatusUp, Method: "arp", MACAddress: "bc:24:11:00:00:03",
	}))
	got, err = hosts.GetHost(ctx, routed)
	require.NoError(t, err)
	require.NotNil(t, got.MACSource)
	assert.Equal(t, MACSourceARP, *got.MACSource)
	outcome, err = hosts.SetRouterARPMAC(ctx, routed, "100.64.251.10", "bc:24:11:00:00:01", "")
	require.NoError(t, err)
	assert.Equal(t, RouterARPUnchanged, outcome, "once seen locally, the router no longer supplies the MAC")

	empty := ""
	cleared, err := networks.UpdateNetwork(ctx, network.ID, network.Name, "100.64.251.0/24", "", "ping",
		true, true, &empty)
	require.NoError(t, err)
	assert.Nil(t, cleared.GatewayIP)
}

// TestMACSource_Integration covers every write of a MAC against Postgres:
// local sightings record arp, a scan writing back the stored MAC keeps the
// source, a merge keeps the source of the MAC it keeps, and resolving a
// conflict gives the host the source of whoever reported the MAC.
func TestMACSource_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	discovery := NewDiscoveryRepository(database)
	const prefix = "100.64.252."
	t.Cleanup(func() {
		_, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address <<= '100.64.252.0/24'::cidr")
	})

	source := func(t *testing.T, id uuid.UUID) string {
		t.Helper()
		var src sql.NullString
		require.NoError(t, database.QueryRowContext(ctx,
			"SELECT mac_source FROM hosts WHERE id = $1", id).Scan(&src))
		return src.String
	}
	hostAt := func(t *testing.T, ip string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		require.NoError(t, database.QueryRowContext(ctx,
			"SELECT id FROM hosts WHERE ip_address = $1::inet AND NOT ip_vacated", ip).Scan(&id))
		return id
	}
	routedHost := func(t *testing.T, ip, mac string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
			ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: HostStatusUp,
		}))
		outcome, err := hosts.SetRouterARPMAC(ctx, id, ip, mac, "")
		require.NoError(t, err)
		require.Equal(t, RouterARPStored, outcome)
		return id
	}
	sighting := func(t *testing.T, ip, mac string) {
		t.Helper()
		_, err := discovery.RecordDiscoveredHost(ctx, &DiscoveredHost{
			IPAddress: ip, Status: HostStatusUp, Method: "arp", MACAddress: mac,
		}, prefix+"0/24", nil, false)
		require.NoError(t, err)
	}

	t.Run("a new host seen locally records arp", func(t *testing.T) {
		sighting(t, prefix+"130", "02:00:00:00:01:30")
		assert.Equal(t, MACSourceARP, source(t, hostAt(t, prefix+"130")))
	})

	t.Run("a local sighting of a router MAC records arp", func(t *testing.T) {
		id := routedHost(t, prefix+"131", "02:00:00:00:01:31")
		sighting(t, prefix+"131", "02:00:00:00:01:31")
		assert.Equal(t, MACSourceARP, source(t, id))
	})

	t.Run("a scan writing back the stored MAC keeps the source", func(t *testing.T) {
		id := routedHost(t, prefix+"132", "02:00:00:00:01:32")
		host, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		require.NoError(t, hosts.CreateOrUpdate(ctx, host))
		assert.Equal(t, MACSourceRouterARP, source(t, id))

		mac, err := net.ParseMAC("02:00:00:00:01:33")
		require.NoError(t, err)
		host.MACAddress = &MACAddr{HardwareAddr: mac}
		require.NoError(t, hosts.CreateOrUpdate(ctx, host))
		assert.Equal(t, MACSourceARP, source(t, id), "a new MAC from a scan is a local sighting")
	})

	t.Run("a merge keeps the source of the MAC it keeps", func(t *testing.T) {
		target := uuid.New()
		require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
			ID: target, IPAddress: IPAddr{IP: net.ParseIP(prefix + "134")}, Status: HostStatusUp,
		}))
		merged := routedHost(t, prefix+"135", "02:00:00:00:01:35")
		_, err := hosts.MergeHosts(ctx, target, merged)
		require.NoError(t, err)
		assert.Equal(t, MACSourceRouterARP, source(t, target))
	})

	t.Run("a router MAC change becomes a conflict; resolving it keeps arp_router", func(t *testing.T) {
		id := routedHost(t, prefix+"136", "02:00:00:00:01:36")
		outcome, err := hosts.SetRouterARPMAC(ctx, id, prefix+"136", "02:00:00:00:01:37", "")
		require.NoError(t, err)
		require.Equal(t, RouterARPConflict, outcome)
		got, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "02:00:00:00:01:36", got.MACAddress.String(), "the host keeps its MAC")

		_, err = hosts.ResolveHostMACConflict(ctx, id, "02:00:00:00:01:37", MACConflictActionSameHost)
		require.NoError(t, err)
		got, err = hosts.GetHost(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "02:00:00:00:01:37", got.MACAddress.String())
		assert.Equal(t, MACSourceRouterARP, source(t, id))

		// The MAC it had is now known, so a switch back is applied directly.
		outcome, err = hosts.SetRouterARPMAC(ctx, id, prefix+"136", "02:00:00:00:01:36", "")
		require.NoError(t, err)
		assert.Equal(t, RouterARPStored, outcome)
	})

	t.Run("a router conflict resolved as a new host gives it arp_router", func(t *testing.T) {
		id := routedHost(t, prefix+"138", "02:00:00:00:01:38")
		outcome, err := hosts.SetRouterARPMAC(ctx, id, prefix+"138", "02:00:00:00:01:39", "")
		require.NoError(t, err)
		require.Equal(t, RouterARPConflict, outcome)

		res, err := hosts.ResolveHostMACConflict(ctx, id, "02:00:00:00:01:39", MACConflictActionNewHost)
		require.NoError(t, err)
		require.NotNil(t, res.NewHostID)
		assert.Equal(t, MACSourceRouterARP, source(t, *res.NewHostID))
		created, err := hosts.GetByIP(ctx, IPAddr{IP: net.ParseIP(prefix + "138")})
		require.NoError(t, err)
		require.Equal(t, *res.NewHostID, created.ID)
		assert.Zero(t, created.DiscoveryCount, "discovery has not seen the new host")
	})

	// The resolved host takes the source of whoever reported the MAC, not
	// the source of the MAC it had. n is each case's own last octet: its IP
	// and its MACs 02:00:00:00:0n:01 (the host's) and :02 (the reported one).
	for _, tc := range []struct {
		action string
		n      int
	}{{MACConflictActionSameHost, 140}, {MACConflictActionNewHost, 150}} {
		resolved := func(t *testing.T, id uuid.UUID, mac string) uuid.UUID {
			t.Helper()
			res, err := hosts.ResolveHostMACConflict(ctx, id, mac, tc.action)
			require.NoError(t, err)
			if res.NewHostID != nil {
				return *res.NewHostID
			}
			return id
		}
		caseAt := func(n int) (ip, hostMAC, reported string) {
			return fmt.Sprintf("%s%d", prefix, n),
				fmt.Sprintf("02:00:00:00:%02x:01", n), fmt.Sprintf("02:00:00:00:%02x:02", n)
		}

		t.Run("a local conflict on a routed host resolved as "+tc.action+" records arp", func(t *testing.T) {
			ip, hostMAC, reported := caseAt(tc.n)
			id := routedHost(t, ip, hostMAC)
			sighting(t, ip, reported)
			got, err := hosts.GetHost(ctx, id)
			require.NoError(t, err)
			require.Equal(t, hostMAC, got.MACAddress.String(), "the sighting is held as a conflict")

			assert.Equal(t, MACSourceARP, source(t, resolved(t, id, reported)))
		})

		t.Run("a router conflict on a host seen locally resolved as "+tc.action+" records arp_router",
			func(t *testing.T) {
				ip, hostMAC, reported := caseAt(tc.n + 1)
				sighting(t, ip, hostMAC)
				id := hostAt(t, ip)
				require.Equal(t, MACSourceARP, source(t, id))
				// Seeing the host locally ends a router conflict, but resolving
				// another conflict can leave one on a host seen locally.
				_, err := database.ExecContext(ctx, `
					INSERT INTO host_mac_conflicts (host_id, reported_mac, mac_source) VALUES ($1, $2, $3)`,
					id, reported, MACSourceRouterARP)
				require.NoError(t, err)

				assert.Equal(t, MACSourceRouterARP, source(t, resolved(t, id, reported)))
			})
	}

	t.Run("a router conflict later seen locally records arp", func(t *testing.T) {
		id := routedHost(t, prefix+"160", "02:00:00:00:01:60")
		outcome, err := hosts.SetRouterARPMAC(ctx, id, prefix+"160", "02:00:00:00:01:61", "")
		require.NoError(t, err)
		require.Equal(t, RouterARPConflict, outcome)
		sighting(t, prefix+"160", "02:00:00:00:01:61")
		// The router reporting it again does not take the local sighting back.
		outcome, err = hosts.SetRouterARPMAC(ctx, id, prefix+"160", "02:00:00:00:01:61", "")
		require.NoError(t, err)
		require.Equal(t, RouterARPConflict, outcome)

		var conflictSource string
		require.NoError(t, database.QueryRowContext(ctx,
			"SELECT mac_source FROM host_mac_conflicts WHERE host_id = $1", id).Scan(&conflictSource))
		assert.Equal(t, MACSourceARP, conflictSource)
	})
}

// TestMACConflictEndsWhenHostIsSeenAgain checks on both paths that another MAC
// reported once at a host's address holds the host against scans that see no
// MAC only until one of the host's own MACs is seen there again.
func TestMACConflictEndsWhenHostIsSeenAgain(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	discovery := NewDiscoveryRepository(database)
	const (
		prefix = "100.64.253."
		macA   = "02:00:00:00:02:0a"
		macB   = "02:00:00:00:02:0b"
		macC   = "02:00:00:00:02:0c"
		macD   = "02:00:00:00:02:0d"
	)
	cleanup := func() {
		_, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address <<= '100.64.253.0/24'::cidr")
	}
	cleanup()
	t.Cleanup(cleanup)

	local := func(t *testing.T, _ uuid.UUID, ip, mac string) {
		t.Helper()
		_, err := discovery.RecordDiscoveredHost(ctx, &DiscoveredHost{
			IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac,
		}, prefix+"0/24", nil, false)
		require.NoError(t, err)
	}
	router := func(t *testing.T, id uuid.UUID, ip, mac string) {
		t.Helper()
		_, err := hosts.SetRouterARPMAC(ctx, id, ip, mac, "")
		require.NoError(t, err)
	}
	// scan stores a scan that saw no MAC at ip, as for any routed host.
	scan := func(ip string) error {
		_, err := hosts.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "", "", time.Time{})
		return err
	}
	newHost := func(t *testing.T, ip string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
			ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: HostStatusUp,
		}))
		return id
	}
	type reportFn = func(t *testing.T, id uuid.UUID, ip, mac string)

	for i, tc := range []struct {
		name   string
		report reportFn
	}{{"router", router}, {"local sighting", local}} {
		t.Run(tc.name+": current MAC", func(t *testing.T) {
			ip := fmt.Sprintf("%s%d", prefix, 10+i)
			id := newHost(t, ip)
			tc.report(t, id, ip, macA)
			require.NoError(t, scan(ip))

			tc.report(t, id, ip, macB)
			tc.report(t, id, ip, macC)
			require.ErrorIs(t, scan(ip), ErrHostHeld, "a live conflict holds the host")

			tc.report(t, id, ip, macA)
			conflicts, err := hosts.GetHostMACConflicts(ctx, id)
			require.NoError(t, err)
			assert.Empty(t, conflicts)
			assert.NoError(t, scan(ip))

			tc.report(t, id, ip, macB)
			assert.ErrorIs(t, scan(ip), ErrHostHeld, "the other MAC seen again is a new conflict")
		})

		t.Run(tc.name+": known MAC", func(t *testing.T) {
			ip := fmt.Sprintf("%s%d", prefix, 20+i)
			id := newHost(t, ip)
			tc.report(t, id, ip, macA)
			require.NoError(t, upsertHostKnownMAC(ctx, database, id, macD))
			tc.report(t, id, ip, macB)
			require.ErrorIs(t, scan(ip), ErrHostHeld)

			tc.report(t, id, ip, macD)
			assert.NoError(t, scan(ip))
		})
	}

	// A gateway's ARP table can still hold the host's old entry when a sweep
	// has just seen another device at the address.
	t.Run("the router ends a conflict seen locally only once it is old", func(t *testing.T) {
		const ip = prefix + "30"
		id := newHost(t, ip)
		router(t, id, ip, macA)
		local(t, id, ip, macB)

		router(t, id, ip, macA)
		require.ErrorIs(t, scan(ip), ErrHostHeld)
		endable := func() bool {
			t.Helper()
			candidates, err := hosts.ListRouterARPCandidates(ctx, ip+"/32")
			require.NoError(t, err)
			require.Len(t, candidates, 1)
			return candidates[0].EndableConflict
		}
		assert.False(t, endable())

		_, err := database.ExecContext(ctx,
			"UPDATE host_mac_conflicts SET last_seen = NOW() - INTERVAL '25 hours' WHERE host_id = $1", id)
		require.NoError(t, err)
		assert.True(t, endable())
		router(t, id, ip, macA)
		assert.NoError(t, scan(ip))

		local(t, id, ip, macB)
		require.ErrorIs(t, scan(ip), ErrHostHeld)
		local(t, id, ip, macA)
		assert.NoError(t, scan(ip), "a local sighting ends it at once")
	})
}
