//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// dnsZoneFixture holds the hosts and network a DNS zone test matches against.
type dnsZoneFixture struct {
	networkID   uuid.UUID
	inNetHost   uuid.UUID // 127.77.1.10, inside the network
	outNetHost  uuid.UUID // 127.77.2.10, outside it
	vacatedHost uuid.UUID // 127.77.1.20, its address taken over
}

func setupDNSZoneFixture(t *testing.T, database *DB) dnsZoneFixture {
	t.Helper()
	ctx := context.Background()
	const cidr = "127.77.1.0/24"
	ips := []string{"127.77.1.10", "127.77.2.10", "127.77.1.20"}

	// Clear rows a killed earlier run may have left behind.
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address <<= '127.77.0.0/16'::inet`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `DELETE FROM networks WHERE cidr = $1::cidr`, cidr)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `DELETE FROM dns_zones WHERE name LIKE 'dnszone-it-%'`)
	require.NoError(t, err)

	f := dnsZoneFixture{networkID: uuid.New(), inNetHost: uuid.New(), outNetHost: uuid.New(), vacatedHost: uuid.New()}
	_, err = database.ExecContext(ctx,
		`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
		f.networkID, "dnszone-it-"+f.networkID.String()[:8], cidr)
	require.NoError(t, err)
	for i, id := range []uuid.UUID{f.inNetHost, f.outNetHost, f.vacatedHost} {
		_, err = database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status, ip_vacated) VALUES ($1, $2::inet, 'up', $3)`,
			id, ips[i], id == f.vacatedHost)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = database.ExecContext(bg, `DELETE FROM dns_zones WHERE name LIKE 'dnszone-it-%'`)
		_, _ = database.ExecContext(bg, `DELETE FROM hosts WHERE ip_address <<= '127.77.0.0/16'::inet`)
		_, _ = database.ExecContext(bg, `DELETE FROM networks WHERE id = $1`, f.networkID)
	})
	return f
}

func zoneRecords() []DNSZoneRecordInput {
	return []DNSZoneRecordInput{
		{FQDN: "a.example.test", RecordType: "A", Value: "127.77.1.10", ResolvedIP: "127.77.1.10", TTL: 300},
		{FQDN: "b.example.test", RecordType: "A", Value: "127.77.2.10", ResolvedIP: "127.77.2.10", TTL: 300},
		{FQDN: "old.example.test", RecordType: "A", Value: "127.77.1.20", ResolvedIP: "127.77.1.20", TTL: 300},
		// A CNAME to a two-address name: one row per address.
		{FQDN: "www.example.test", RecordType: "CNAME", Value: "lb.example.test", ResolvedIP: "127.77.1.10"},
		{FQDN: "www.example.test", RecordType: "CNAME", Value: "lb.example.test", ResolvedIP: "127.77.2.10"},
		{FQDN: "ext.example.test", RecordType: "CNAME", Value: "cdn.other.test"},
		{FQDN: "example.test", RecordType: "TXT", Value: "v=spf1 -all"},
		// A repeat is dropped.
		{FQDN: "example.test", RecordType: "TXT", Value: "v=spf1 -all"},
	}
}

// setTo is an update that stores in as is.
func setTo(in DNSZoneInput) DNSZoneUpdateFunc {
	return func(*DNSZone, func() (string, error)) (DNSZoneInput, error) { return in, nil }
}

func TestDNSZoneRepository_Integration(t *testing.T) {
	setTestSecretKey(t)
	database := connectTestDB(t)
	ctx := context.Background()
	f := setupDNSZoneFixture(t, database)
	repo := NewDNSZoneRepository(database)

	input := DNSZoneInput{
		Name: "dnszone-it-global", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Config:  DNSZoneConfig{Server: "127.0.0.1:53", TSIGName: "xfr-key"},
		Enabled: true, SyncIntervalMinutes: 60, Secret: "c2VjcmV0",
	}
	zone, err := repo.Create(ctx, input)
	require.NoError(t, err)
	assert.True(t, zone.HasSecret)
	assert.Equal(t, "xfr-key", zone.Config.TSIGName)

	t.Run("secret is stored encrypted and returned only for sync", func(t *testing.T) {
		var enc string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT secret_enc FROM dns_zones WHERE id = $1`, zone.ID).Scan(&enc))
		assert.NotEqual(t, "c2VjcmV0", enc)

		withSecret, err := repo.GetWithSecret(ctx, zone.ID)
		require.NoError(t, err)
		assert.Equal(t, "c2VjcmV0", withSecret.Secret)
	})

	t.Run("duplicate name conflicts", func(t *testing.T) {
		dup := input
		dup.Name = "DNSZONE-IT-GLOBAL"
		_, err := repo.Create(ctx, dup)
		assert.True(t, errors.IsConflict(err), "got %v", err)
	})

	t.Run("sync replaces records and matches non-vacated hosts", func(t *testing.T) {
		serial := int64(2026122101)
		stats, err := repo.ReplaceZoneRecords(ctx, zone.ID, zone.ConfigVersion, &serial, zoneRecords())
		require.NoError(t, err)
		assert.Equal(t, 7, stats.RecordCount)
		assert.Equal(t, 2, stats.MatchedHosts)

		got, err := repo.Get(ctx, zone.ID)
		require.NoError(t, err)
		require.NotNil(t, got.LastSerial)
		assert.Equal(t, serial, *got.LastSerial)
		assert.NotNil(t, got.LastSyncedAt)
		assert.Nil(t, got.LastError)

		matched := true
		recs, total, err := repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{Matched: &matched}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, 4, total)
		for _, r := range recs {
			assert.NotEqual(t, "old.example.test", r.FQDN, "vacated host must not match")
		}

		hostRecs, err := repo.ListHostDNSRecords(ctx, f.inNetHost)
		require.NoError(t, err)
		require.Len(t, hostRecs, 2)
		assert.Equal(t, "a.example.test", hostRecs[0].FQDN)
		assert.Equal(t, "www.example.test", hostRecs[1].FQDN)
		assert.Equal(t, "example.test", hostRecs[1].ZoneName)
		assert.Equal(t, "dnszone-it-global", hostRecs[1].ZoneLabel)
	})

	t.Run("record filters", func(t *testing.T) {
		unmatched := false
		recs, total, err := repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{Matched: &unmatched}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, 3, total)
		assert.Len(t, recs, 3)

		_, total, err = repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{RecordType: "cname"}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, 3, total)

		recs, total, err = repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{Search: "127.77.2"}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, 2, total)
		for _, r := range recs {
			require.NotNil(t, r.ResolvedIP)
			assert.Equal(t, "127.77.2.10", *r.ResolvedIP)
		}

		recs, total, err = repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{}, 2, 2)
		require.NoError(t, err)
		assert.EqualValues(t, 7, total)
		assert.Len(t, recs, 2)
	})

	t.Run("a failed sync keeps the records", func(t *testing.T) {
		require.NoError(t, repo.RecordSyncError(ctx, zone.ID, zone.ConfigVersion, "connection refused"))
		got, err := repo.Get(ctx, zone.ID)
		require.NoError(t, err)
		require.NotNil(t, got.LastError)
		assert.Equal(t, "connection refused", *got.LastError)
		assert.Equal(t, 7, got.LastRecordCount)
		_, total, err := repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, 7, total)
	})

	t.Run("a network-scoped zone matches only hosts in that network", func(t *testing.T) {
		scoped := input
		scoped.Name = "dnszone-it-scoped"
		scoped.NetworkID = &f.networkID
		scoped.Secret = ""
		sz, err := repo.Create(ctx, scoped)
		require.NoError(t, err)
		assert.False(t, sz.HasSecret)

		stats, err := repo.ReplaceZoneRecords(ctx, sz.ID, sz.ConfigVersion, nil, zoneRecords())
		require.NoError(t, err)
		assert.Equal(t, 1, stats.MatchedHosts)

		zones, err := repo.List(ctx, DNSZoneFilter{NetworkID: &f.networkID})
		require.NoError(t, err)
		require.Len(t, zones, 1)
		assert.Equal(t, sz.ID, zones[0].ID)
	})

	t.Run("update keeps, replaces and clears the secret", func(t *testing.T) {
		upd := input
		upd.Secret = ""
		upd.SyncIntervalMinutes = 0
		got, err := repo.Update(ctx, zone.ID, setTo(upd))
		require.NoError(t, err)
		assert.True(t, got.HasSecret)
		assert.Equal(t, 0, got.SyncIntervalMinutes)
		withSecret, err := repo.GetWithSecret(ctx, zone.ID)
		require.NoError(t, err)
		assert.Equal(t, "c2VjcmV0", withSecret.Secret)

		upd.Secret = "bmV3"
		_, err = repo.Update(ctx, zone.ID, setTo(upd))
		require.NoError(t, err)
		withSecret, err = repo.GetWithSecret(ctx, zone.ID)
		require.NoError(t, err)
		assert.Equal(t, "bmV3", withSecret.Secret)

		upd.Secret = ""
		upd.ClearSecret = true
		got, err = repo.Update(ctx, zone.ID, setTo(upd))
		require.NoError(t, err)
		assert.False(t, got.HasSecret)
	})

	t.Run("due zones", func(t *testing.T) {
		due, err := repo.ListDueForSync(ctx)
		require.NoError(t, err)
		// The global zone now syncs only on request; the scoped zone synced just now.
		assert.NotContains(t, due, zone.ID)

		_, err = database.ExecContext(ctx,
			`UPDATE dns_zones SET last_attempted_at = NOW() - interval '2 hours' WHERE name = 'dnszone-it-scoped'`)
		require.NoError(t, err)
		due, err = repo.ListDueForSync(ctx)
		require.NoError(t, err)
		assert.Len(t, due, 1)
	})

	t.Run("delete cascades to records and is not found after", func(t *testing.T) {
		require.NoError(t, repo.Delete(ctx, zone.ID))
		var n int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM dns_zone_records WHERE zone_id = $1`, zone.ID).Scan(&n))
		assert.Zero(t, n)

		assert.True(t, errors.IsNotFound(repo.Delete(ctx, zone.ID)))
		_, err := repo.Get(ctx, zone.ID)
		assert.True(t, errors.IsNotFound(err))
		_, err = repo.ReplaceZoneRecords(ctx, zone.ID, zone.ConfigVersion, nil, zoneRecords())
		assert.True(t, errors.IsNotFound(err))
		assert.True(t, errors.IsNotFound(repo.RecordSyncError(ctx, zone.ID, zone.ConfigVersion, "x")))
		_, _, err = repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{}, 0, 50)
		assert.True(t, errors.IsNotFound(err))
	})

	t.Run("schema rejects bad zone names and intervals", func(t *testing.T) {
		bad := input
		bad.Name = "dnszone-it-bad"
		bad.ZoneName = "Example.test."
		_, err := repo.Create(ctx, bad)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)

		bad.ZoneName = "example.test"
		bad.SyncIntervalMinutes = 3
		_, err = repo.Create(ctx, bad)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	})
}

func TestDNSZoneRepository_StaleSyncStoresNothing(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	setupDNSZoneFixture(t, database)
	repo := NewDNSZoneRepository(database)

	input := DNSZoneInput{
		Name: "dnszone-it-stale", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Config: DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
	}
	zone, err := repo.Create(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, int64(1), zone.ConfigVersion)

	// A sync reads the zone, then an update points it at another server.
	read, err := repo.GetWithSecret(ctx, zone.ID)
	require.NoError(t, err)
	moved := input
	moved.Config.Server = "127.0.0.2:53"
	updated, err := repo.Update(ctx, zone.ID, setTo(moved))
	require.NoError(t, err)
	assert.Equal(t, read.ConfigVersion+1, updated.ConfigVersion)

	// The sync, finishing late, stores neither records nor an error.
	_, err = repo.ReplaceZoneRecords(ctx, zone.ID, read.ConfigVersion, nil, zoneRecords())
	assert.ErrorIs(t, err, ErrDNSZoneConfigChanged)
	assert.True(t, errors.IsConflict(err))
	err = repo.RecordSyncError(ctx, zone.ID, read.ConfigVersion, "connection refused")
	assert.ErrorIs(t, err, ErrDNSZoneConfigChanged)

	got, err := repo.Get(ctx, zone.ID)
	require.NoError(t, err)
	assert.Nil(t, got.LastAttemptedAt, "the zone stays due for a sync with its new settings")
	assert.Nil(t, got.LastSyncedAt)
	assert.Nil(t, got.LastError)
	assert.Zero(t, got.LastRecordCount)
	_, total, err := repo.ListZoneRecords(ctx, zone.ID, DNSZoneRecordFilter{}, 0, 50)
	require.NoError(t, err)
	assert.Zero(t, total)
	due, err := repo.ListDueForSync(ctx)
	require.NoError(t, err)
	assert.Contains(t, due, zone.ID)

	// A sync of the new settings stores.
	_, err = repo.ReplaceZoneRecords(ctx, zone.ID, updated.ConfigVersion, nil, zoneRecords())
	require.NoError(t, err)
}

func TestDNSZoneRepository_ConcurrentUpdatesApplyInTurn(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	setupDNSZoneFixture(t, database)
	repo := NewDNSZoneRepository(database)

	input := DNSZoneInput{
		Name: "dnszone-it-concurrent", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Config: DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
	}
	zone, err := repo.Create(ctx, input)
	require.NoError(t, err)

	// The first update holds the row while the second starts: the second
	// prepares from what the first stored, not from what both read.
	var mu sync.Mutex
	seen := make([]int64, 0, 2)
	firstIn, release := make(chan struct{}), make(chan struct{})
	update := func(server string, hold bool) {
		_, err := repo.Update(ctx, zone.ID, func(current *DNSZone, _ func() (string, error)) (DNSZoneInput, error) {
			mu.Lock()
			seen = append(seen, current.ConfigVersion)
			mu.Unlock()
			if hold {
				close(firstIn)
				<-release
			}
			next := input
			next.Config.Server = server
			return next, nil
		})
		assert.NoError(t, err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); update("127.0.0.2:53", true) }()
	<-firstIn
	go func() { defer wg.Done(); update("127.0.0.3:53", false) }()
	time.Sleep(100 * time.Millisecond) // let the second block on the row lock
	close(release)
	wg.Wait()

	assert.Equal(t, []int64{zone.ConfigVersion, zone.ConfigVersion + 1}, seen)
	got, err := repo.Get(ctx, zone.ID)
	require.NoError(t, err)
	assert.Equal(t, zone.ConfigVersion+2, got.ConfigVersion)
	assert.Equal(t, "127.0.0.3:53", got.Config.Server)
}

// A synced zone's forward names find their hosts in the host search, and the
// host list carries them for display names.
func TestHostRepository_DNSZoneNamesIntegration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	f := setupDNSZoneFixture(t, database)
	zones := NewDNSZoneRepository(database)
	hosts := NewHostRepository(database)

	zone, err := zones.Create(ctx, DNSZoneInput{
		Name: "dnszone-it-hostnames", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Config: DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
	})
	require.NoError(t, err)
	_, err = zones.ReplaceZoneRecords(ctx, zone.ID, zone.ConfigVersion, nil, zoneRecords())
	require.NoError(t, err)

	t.Run("search by a CNAME alias finds the hosts it points at", func(t *testing.T) {
		listed, total, err := hosts.ListHosts(ctx, &HostFilters{Search: "WWW.example", Network: "127.77.0.0/16"}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(2), total)
		ids := make([]uuid.UUID, 0, len(listed))
		for _, h := range listed {
			ids = append(ids, h.ID)
		}
		assert.ElementsMatch(t, []uuid.UUID{f.inNetHost, f.outNetHost}, ids)
	})

	t.Run("search by an address record finds its host", func(t *testing.T) {
		listed, total, err := hosts.ListHosts(ctx, &HostFilters{Search: "a.example.test"}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, listed, 1)
		assert.Equal(t, f.inNetHost, listed[0].ID)
	})

	t.Run("list rows carry the host's forward names, not TXT", func(t *testing.T) {
		listed, _, err := hosts.ListHosts(ctx, &HostFilters{Network: "127.77.1.10/32"}, 0, 10)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		names := make([]string, 0, len(listed[0].DNSZoneNames))
		for _, n := range listed[0].DNSZoneNames {
			names = append(names, n.RecordType+" "+n.FQDN)
			assert.Equal(t, "example.test", n.ZoneName)
		}
		assert.Equal(t, []string{"A a.example.test", "CNAME www.example.test"}, names)
	})
}

// hostZoneNames returns the DNS zone names each host found by filters has.
func hostZoneNames(t *testing.T, repo *HostRepository, filters *HostFilters) map[uuid.UUID][]string {
	t.Helper()
	listed, total, err := repo.ListHosts(context.Background(), filters, 0, 50)
	require.NoError(t, err)
	assert.EqualValues(t, len(listed), total)
	out := make(map[uuid.UUID][]string, len(listed))
	for _, h := range listed {
		out[h.ID] = []string{}
		for _, n := range h.DNSZoneNames {
			out[h.ID] = append(out[h.ID], n.FQDN)
		}
	}
	return out
}

// After DHCP hands an address to another host, the names of that address go
// with it right away, not at the zone's next sync.
func TestDNSZoneRecords_FollowReassignedAddress(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	f := setupDNSZoneFixture(t, database)
	zones := NewDNSZoneRepository(database)
	hosts := NewHostRepository(database)

	create := func(name string, networkID *uuid.UUID, records []DNSZoneRecordInput) *DNSZone {
		z, err := zones.Create(ctx, DNSZoneInput{
			Name: name, ZoneName: "example.test", Provider: DNSZoneProviderAXFR, NetworkID: networkID,
			Config: DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
		})
		require.NoError(t, err)
		_, err = zones.ReplaceZoneRecords(ctx, z.ID, z.ConfigVersion, nil, records)
		require.NoError(t, err)
		return z
	}
	global := create("dnszone-it-moved", nil, []DNSZoneRecordInput{
		{FQDN: "node.example.test", RecordType: "A", Value: "127.77.1.10", ResolvedIP: "127.77.1.10"},
		{FQDN: "alias.example.test", RecordType: "CNAME", Value: "node.example.test", ResolvedIP: "127.77.1.10"},
		{FQDN: "free.example.test", RecordType: "A", Value: "127.77.1.11", ResolvedIP: "127.77.1.11"},
		{FQDN: "far.example.test", RecordType: "A", Value: "127.77.2.30", ResolvedIP: "127.77.2.30"},
	})
	scoped := create("dnszone-it-moved-scoped", &f.networkID, []DNSZoneRecordInput{
		{FQDN: "in.example.test", RecordType: "A", Value: "127.77.1.11", ResolvedIP: "127.77.1.11"},
		{FQDN: "out.example.test", RecordType: "A", Value: "127.77.2.30", ResolvedIP: "127.77.2.30"},
	})

	hostA, hostB := f.inNetHost, uuid.New()
	names := func(id uuid.UUID) []string {
		recs, err := zones.ListHostDNSRecords(ctx, id)
		require.NoError(t, err)
		out := make([]string, 0, len(recs))
		for _, r := range recs {
			require.NotNil(t, r.HostID)
			assert.Equal(t, id, *r.HostID)
			out = append(out, r.FQDN)
		}
		return out
	}
	search := func(term string) map[uuid.UUID][]string {
		return hostZoneNames(t, hosts, &HostFilters{Search: term, Network: "127.77.0.0/16"})
	}
	owners := func(z *DNSZone, matched bool) map[string]uuid.UUID {
		recs, total, err := zones.ListZoneRecords(ctx, z.ID, DNSZoneRecordFilter{Matched: &matched}, 0, 50)
		require.NoError(t, err)
		assert.EqualValues(t, len(recs), total)
		out := map[string]uuid.UUID{}
		for _, r := range recs {
			assert.Equal(t, matched, r.HostID != nil, r.FQDN)
			if r.HostID != nil {
				out[r.FQDN] = *r.HostID
			} else {
				out[r.FQDN] = uuid.Nil
			}
		}
		return out
	}

	require.Equal(t, []string{"alias.example.test", "node.example.test"}, names(hostA))
	require.Contains(t, search("alias.example"), hostA)

	// Host A moves from .10 to .11 and host B is given .10; no sync runs.
	_, err := database.ExecContext(ctx, `UPDATE hosts SET ip_address = '127.77.1.11' WHERE id = $1`, hostA)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '127.77.1.10', 'up')`, hostB)
	require.NoError(t, err)

	t.Run("host records", func(t *testing.T) {
		assert.Equal(t, []string{"alias.example.test", "node.example.test"}, names(hostB))
		assert.Equal(t, []string{"free.example.test", "in.example.test"}, names(hostA))
	})
	t.Run("host search and list names", func(t *testing.T) {
		assert.Equal(t, map[uuid.UUID][]string{
			hostB: {"alias.example.test", "node.example.test"},
		}, search("alias.example"))
		assert.Equal(t, map[uuid.UUID][]string{
			hostA: {"free.example.test", "in.example.test"},
		}, search("free.example"))
	})
	t.Run("zone records", func(t *testing.T) {
		assert.Equal(t, map[string]uuid.UUID{
			"node.example.test": hostB, "alias.example.test": hostB, "free.example.test": hostA,
		}, owners(global, true))
		assert.Equal(t, map[string]uuid.UUID{"far.example.test": uuid.Nil}, owners(global, false))
	})

	t.Run("a scoped zone names no host outside its network", func(t *testing.T) {
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET ip_address = '127.77.2.30' WHERE id = $1`, f.outNetHost)
		require.NoError(t, err)

		assert.Equal(t, map[string]uuid.UUID{"in.example.test": hostA}, owners(scoped, true))
		assert.Equal(t, map[string]uuid.UUID{"out.example.test": uuid.Nil}, owners(scoped, false))
		assert.Equal(t, []string{"far.example.test"}, names(f.outNetHost), "only the global zone names it")
		assert.Empty(t, search("out.example"))
		assert.Equal(t, map[uuid.UUID][]string{f.outNetHost: {"far.example.test"}}, search("far.example"))
	})

	t.Run("a vacated host has no zone names", func(t *testing.T) {
		_, err := database.ExecContext(ctx, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, hostB)
		require.NoError(t, err)

		assert.Empty(t, names(hostB))
		assert.Empty(t, search("alias.example"))
		listed := hostZoneNames(t, hosts, &HostFilters{Network: "127.77.1.10/32"})
		assert.Equal(t, map[uuid.UUID][]string{hostB: {}}, listed)
		assert.Equal(t, map[string]uuid.UUID{"free.example.test": hostA, "far.example.test": f.outNetHost},
			owners(global, true))
	})
}

func TestDNSZoneRepository_UpdateKeepsRecordsInLine(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	f := setupDNSZoneFixture(t, database)
	repo := NewDNSZoneRepository(database)

	base := DNSZoneInput{
		Name: "dnszone-it-edited", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Config: DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
	}
	zone, err := repo.Create(ctx, base)
	require.NoError(t, err)
	// syncZone stores the zone's records, after a failed attempt left an error.
	syncZone := func(t *testing.T) *DNSZone {
		t.Helper()
		z, err := repo.Get(ctx, zone.ID)
		require.NoError(t, err)
		serial := int64(7)
		_, err = repo.ReplaceZoneRecords(ctx, z.ID, z.ConfigVersion, &serial, zoneRecords())
		require.NoError(t, err)
		require.NoError(t, repo.RecordSyncError(ctx, z.ID, z.ConfigVersion, "timeout"))
		z, err = repo.Get(ctx, z.ID)
		require.NoError(t, err)
		require.Equal(t, 7, z.LastRecordCount)
		return z
	}
	storedMatches := func(t *testing.T) (records int, hosts []uuid.UUID) {
		t.Helper()
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM dns_zone_records WHERE zone_id = $1`, zone.ID).Scan(&records))
		require.NoError(t, database.SelectContext(ctx, &hosts,
			`SELECT DISTINCT host_id FROM dns_zone_records WHERE zone_id = $1 AND host_id IS NOT NULL`, zone.ID))
		return records, hosts
	}
	update := func(t *testing.T, in DNSZoneInput) *DNSZone {
		t.Helper()
		returned, err := repo.Update(ctx, zone.ID, setTo(in))
		require.NoError(t, err)
		stored, err := repo.Get(ctx, zone.ID)
		require.NoError(t, err)
		assert.Equal(t, stored, returned, "the update returns the zone as stored")
		assert.Nil(t, stored.LastAttemptedAt, "the zone is due for a sync")
		return stored
	}

	renamed, switched := base, base
	renamed.ZoneName = "other.test"
	switched.Provider = DNSZoneProviderAzureDNS
	for name, in := range map[string]DNSZoneInput{"zone name": renamed, "provider": switched} {
		t.Run("changing the "+name+" clears the records", func(t *testing.T) {
			update(t, base)
			before := syncZone(t)

			got := update(t, in)

			assert.Equal(t, before.ConfigVersion+1, got.ConfigVersion)
			assert.Nil(t, got.LastSyncedAt)
			assert.Nil(t, got.LastSerial)
			assert.Nil(t, got.LastError)
			assert.Zero(t, got.LastRecordCount)
			assert.Zero(t, got.LastMatchedHosts)
			records, _ := storedMatches(t)
			assert.Zero(t, records)
		})
	}

	t.Run("changing the network matches the records anew", func(t *testing.T) {
		update(t, base)
		before := syncZone(t)
		require.Equal(t, 2, before.LastMatchedHosts)

		scoped := base
		scoped.NetworkID = &f.networkID
		got := update(t, scoped)
		records, matched := storedMatches(t)
		assert.Equal(t, 7, records)
		assert.Equal(t, []uuid.UUID{f.inNetHost}, matched)
		assert.Equal(t, 1, got.LastMatchedHosts)
		assert.Equal(t, 7, got.LastRecordCount)
		assert.Equal(t, before.LastSyncedAt, got.LastSyncedAt)
		assert.Equal(t, before.LastSerial, got.LastSerial)

		got = update(t, base)
		_, matched = storedMatches(t)
		assert.ElementsMatch(t, []uuid.UUID{f.inNetHost, f.outNetHost}, matched)
		assert.Equal(t, 2, got.LastMatchedHosts)
	})

	t.Run("other changes keep the records", func(t *testing.T) {
		before := syncZone(t)
		moved := base
		moved.Name, moved.Config.Server = "dnszone-it-edited-2", "127.0.0.2:53"
		got := update(t, moved)
		assert.Equal(t, before.LastRecordCount, got.LastRecordCount)
		assert.Equal(t, before.LastMatchedHosts, got.LastMatchedHosts)
		records, _ := storedMatches(t)
		assert.Equal(t, 7, records)
	})
}

// The host list carries each host's SNMP name for display names.
func TestHostRepository_SNMPNamesIntegration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	f := setupDNSZoneFixture(t, database)
	sysName := "core-sw"
	snmp := NewSNMPRepository(database)
	requireHeld(t)(snmp.UpsertSNMPData(ctx, "127.77.1.10", &HostSNMPData{HostID: f.inNetHost, SysName: &sysName}))
	requireHeld(t)(snmp.UpsertSNMPData(ctx, "127.77.2.10", &HostSNMPData{HostID: f.outNetHost}))

	listed, _, err := NewHostRepository(database).ListHosts(ctx, &HostFilters{Network: "127.77.0.0/16"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, listed, 3)
	for _, h := range listed {
		if h.ID != f.inNetHost {
			assert.Nil(t, h.SNMPName)
			continue
		}
		require.NotNil(t, h.SNMPName)
		assert.Equal(t, sysName, h.SNMPName.SysName)
		assert.False(t, h.SNMPName.CollectedAt.IsZero())
	}
}
