//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestAdapterSightingMigration(t *testing.T) {
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, baselineOnly(t, database).Up(ctx))
	_, err := database.ExecContext(ctx, `WITH old AS (
		INSERT INTO hosts(ip_address,mac_address,mac_source,status,vendor)
		VALUES('192.0.2.71','fc:ff:ff:00:53:71','arp','up','Denon') RETURNING id,mac_address)
		INSERT INTO host_known_macs(host_id,mac_address) SELECT id,mac_address FROM old`)
	require.NoError(t, err)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	f := &retentionFixture{t: t, db: database, ctx: ctx}
	const ip, mac = "192.0.2.71", "fc:ff:ff:00:53:71"
	var id uuid.UUID
	require.NoError(t, database.GetContext(ctx, &id, "SELECT id FROM hosts WHERE ip_address=$1", ip))
	require.Zero(t, f.count("SELECT count(*) FROM adapter_sightings"))
	f.exec(`INSERT INTO dns_cache(direction,lookup_key,resolved_value,resolved_at)
		VALUES ('reverse',$1,'AVC-X4800H.example',clock_timestamp())`, ip)
	answer := func() identity.AnswerState {
		t.Helper()
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, []string{"denon-avc-x4800h"}, suggested(&a))
		return a.State
	}
	assert.Equal(t, identity.AnswerUnidentified, answer())
	_, err = NewDiscoveryRepository(database).RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip, MACAddress: mac, Status: "up", Method: "arp",
	}, "192.0.2.0/24", nil, true)
	require.NoError(t, err)
	assert.Equal(t, identity.AnswerUnidentified, answer())
	f.scanAdapter(ip, mac, time.Now())
	assert.Equal(t, identity.AnswerUnidentified, answer())
	f.exec(`UPDATE hosts SET vendor=NULL WHERE id=$1`, id)
	repo := NewHostRepository(database)
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: "up", Vendor: new("Denon"),
	}))
	assert.Equal(t, identity.AnswerUnidentified, answer())
}

func TestAdapterSightingBoundaries(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, mac = "192.0.2.72", "02:00:5e:00:53:72"
	id := f.host(ip)
	f.exec(`UPDATE hosts SET mac_address=$2, mac_source='arp' WHERE id=$1`, id, mac)
	f.exec(`INSERT INTO host_known_macs(host_id,mac_address) VALUES ($1,$2)`, id, mac)
	seen := func() time.Time { return f.evidence(id).Adapter.ObservedAt }
	assert.True(t, seen().IsZero(), "MAC history is not a sighting")
	f.scanAdapter(ip, mac, time.Now())
	at := seen()
	require.False(t, at.IsZero())
	f.scanAdapter(ip, mac, at.Add(-time.Hour))
	assert.True(t, at.Equal(seen()), "a late scan cannot move the time back")
	f.exec(`UPDATE hosts SET mac_address='02:00:5e:00:53:73' WHERE id=$1`, id)
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, mac)
	assert.True(t, seen().IsZero())
	f.scanAdapter(ip, mac, time.Now())
	f.exec(`UPDATE hosts SET ip_address='192.0.2.73' WHERE id=$1`, id)
	assert.True(t, seen().IsZero())
	f.scanAdapter("192.0.2.73", mac, time.Now())
	f.exec(`UPDATE hosts SET ip_vacated=true WHERE id=$1`, id)
	assert.True(t, seen().IsZero())
}

func TestAdapterSightingDiscoveryMove(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const mac = "00:00:5e:00:53:74"
	discover := func(ip, addr string) SightingOutcome {
		got, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
			IPAddress: ip, MACAddress: addr, Method: "arp", Status: "up",
		}, "192.0.2.0/24", nil, true)
		require.NoError(t, err)
		return got
	}
	require.True(t, discover("192.0.2.74", mac).Created)
	var id uuid.UUID
	require.NoError(t, f.db.GetContext(f.ctx, &id, "SELECT id FROM hosts WHERE mac_address=$1", mac))
	seen := func() time.Time { return f.evidence(id).Adapter.ObservedAt }
	first := seen()
	require.False(t, first.IsZero())
	discover("192.0.2.74", "")
	assert.True(t, first.Equal(seen()))
	// A DNS result is not a reply from the device, even if the
	// discovery record carries the known MAC.
	_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
		IPAddress: "192.0.2.74", MACAddress: mac, Method: DiscoveryMethodDNS, Status: "up",
	}, "192.0.2.0/24", nil, false)
	require.NoError(t, err)
	assert.True(t, first.Equal(seen()), "a name cannot refresh its own confirmation")
	discover("192.0.2.74", mac)
	second := seen()
	require.True(t, second.After(first))
	require.Equal(t, "192.0.2.74", discover("192.0.2.75", mac).MovedFromIP)
	assert.True(t, seen().After(second))
}

func TestAdapterVendorOnReturn(t *testing.T) {
	const ip, first, second = "192.0.2.55", "00:00:5e:00:53:55", "00:00:5e:00:53:56"
	for _, address := range []string{ip, "192.0.2.56"} {
		t.Run(address, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			discover := func(addr, mac, vendor string) SightingOutcome {
				got, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
					IPAddress: addr, MACAddress: mac, Vendor: vendor, Method: "arp", Status: "up",
				}, "192.0.2.0/24", nil, true)
				require.NoError(t, err)
				return got
			}
			require.True(t, discover(ip, first, "").Created)
			var id uuid.UUID
			require.NoError(t, f.db.GetContext(f.ctx, &id, "SELECT id FROM hosts WHERE ip_address=$1", ip))
			const vendor = "Denon"
			require.True(t, discover(ip, second, vendor).RecordedConflict)
			_, err := NewHostRepository(f.db).ResolveHostMACConflict(f.ctx, id, second, MACConflictActionSameHost)
			require.NoError(t, err)
			discover(ip, second, "")
			require.Equal(t, vendor, f.evidence(id).Vendor)
			discover(address, first, "")
			assert.Empty(t, f.evidence(id).Vendor)
			f.exec(`INSERT INTO dns_cache(direction,lookup_key,resolved_value,resolved_at)
				VALUES ('reverse',$1,'AVC-X4800H.example',clock_timestamp())`, address)
			a := f.resolve(id).Identity.Hardware
			assert.Equal(t, identity.AnswerUnidentified, a.State)
			assert.Equal(t, []string{"denon-avc-x4800h"}, suggested(&a))
			discover(address, first, "Example Devices")
			assert.Equal(t, "Example Devices", f.evidence(id).Vendor)
		})
	}
}

func TestAdapterChangeWithinTransaction(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.65"
	id := f.host(ip)
	tx, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, mac := range []string{"00:00:5e:00:53:65", "00:00:5e:00:53:66"} {
		h := &DiscoveredHost{IPAddress: ip, Status: "up", Method: "arp", MACAddress: mac, SweepStarted: time.Now()}
		_, err = tx.ExecContext(f.ctx, updateDiscoveredHostByIPSQL, h.args()...)
		require.NoError(t, err)
		require.NoError(t, h.recordAdapter(f.ctx, tx))
	}
	require.NoError(t, tx.Commit())
	assert.False(t, f.evidence(id).Adapter.ObservedAt.IsZero())
}

func TestLearnAdapterWithoutVendor(t *testing.T) {
	const ip, mac = "192.0.2.67", "fc:ff:ff:00:53:67"
	for _, path := range []string{"scan", "router", "upsert"} {
		t.Run(path, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			id := f.host(ip)
			f.exec("UPDATE hosts SET vendor='Example Devices' WHERE id=$1", id)
			repo := NewHostRepository(f.db)
			switch path {
			case "scan":
				f.scanAdapter(ip, mac, time.Now())
			case "router":
				outcome, err := repo.SetRouterARPMAC(f.ctx, id, ip, mac, "")
				require.NoError(t, err)
				require.Equal(t, RouterARPStored, outcome)
			case "upsert":
				f.exec("UPDATE hosts SET mac_address='00:00:5e:00:53:68' WHERE id=$1", id)
				hw, err := net.ParseMAC(mac)
				require.NoError(t, err)
				require.NoError(t, repo.CreateOrUpdate(f.ctx, &Host{
					ID: uuid.New(), IPAddress: IPAddr{IP: net.ParseIP(ip)},
					Status: HostStatusUp, MACAddress: &MACAddr{HardwareAddr: hw},
				}))
			}
			assert.Equal(t, 1, f.count(
				"SELECT count(*) FROM hosts WHERE id=$1 AND mac_address=$2 AND vendor IS NULL", id, mac))
		})
	}
}

func TestMergeHosts_BorrowedAdapter(t *testing.T) {
	f := newMergeFixture(t)
	const live = mergeRoleUp + ", vendor='Example Devices'"
	const old = mergeRoleStale + ", mac_address='00:00:5e:00:53:69',vendor='Other Devices'"
	f.mergeDirections(t, live, old, func(t *testing.T, m mergePair) {
		f.merge(t, m.target, m.source)
		assert.Empty(t, f.evidence(m.target).Vendor)
	})
}

func TestAdapterCorroboration(t *testing.T) {
	const ip, mac, vendor = "192.0.2.81", "00:00:5e:00:53:81", "Denon"
	f := newMigratedRetentionFixture(t)
	id := f.host(ip)
	f.exec("UPDATE hosts SET mac_address=$1,vendor=$2 WHERE id=$3", mac, vendor, id)
	f.exec(`INSERT INTO dns_cache(direction,lookup_key,resolved_value,resolved_at)
 VALUES ('reverse',$1,'AVC-X4800H.example',clock_timestamp())`, ip)
	now := time.Now()
	for _, tc := range []struct {
		name, address, adapter, maker string
		period                        int
		seen                          time.Time
		want                          identity.AnswerState
	}{
		{"same observation", ip, mac, vendor, 0, now, identity.AnswerAccepted},
		{"missing maker", ip, mac, "", 0, now, identity.AnswerUnidentified},
		{"other maker", ip, mac, "Example", 0, now, identity.AnswerUnidentified},
		{"other MAC", ip, "00:00:5e:00:53:82", vendor, 0, now, identity.AnswerUnidentified},
		{"other address", "192.0.2.82", mac, vendor, 0, now, identity.AnswerUnidentified},
		{"other period", ip, mac, vendor, -1, now, identity.AnswerUnidentified},
		{"expired", ip, mac, vendor, 0, now.Add(-31 * 24 * time.Hour), identity.AnswerUnidentified},
		{"future", ip, mac, vendor, 0, now.Add(time.Hour), identity.AnswerUnidentified},
		{"no observation", ip, mac, vendor, 0, time.Time{}, identity.AnswerUnidentified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.exec("DELETE FROM adapter_sightings")
			if !tc.seen.IsZero() {
				f.exec(`INSERT INTO adapter_sightings(host_id,address,mac,vendor,period,observed_at)
 VALUES ($1,$2,$3,$4,address_period($5)+$6,$7)`, id, tc.address, tc.adapter, tc.maker, ip, tc.period, tc.seen)
			}
			a := f.resolve(id).Identity.Hardware
			assert.Equal(t, tc.want, a.State)
			require.NotNil(t, a.Shown)
			assert.Equal(t, new("denon-avc-x4800h"), a.Shown.Target.ProductID)
		})
	}
}

func TestAdapterSightingVendorContinuity(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, mac = "192.0.2.87", "fc:ff:ff:00:53:87"
	started := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
		IPAddress: ip, Status: "up", Method: "arp", MACAddress: mac, Vendor: "Example Labs", SweepStarted: started,
	}, "192.0.2.0/24", nil, true)
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, f.db.GetContext(f.ctx, &id, "SELECT id FROM hosts WHERE ip_address=$1", ip))
	a := f.evidence(id).Adapter
	require.True(t, started.Equal(a.ObservedAt))
	assert.Equal(t, "Example Labs", a.Vendor)
	f.scanAdapter(ip, mac, time.Now())
	assert.Equal(t, "Example Labs", f.evidence(id).Adapter.Vendor)
	f.reclaim(id)
	f.scanAdapter(ip, mac, time.Now())
	assert.Empty(t, f.evidence(id).Adapter.Vendor)
}

func TestScanNewAdapter(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, mac = "192.0.2.89", "00:00:5e:00:53:89"
	at := time.Now().Truncate(time.Microsecond)
	f.scanAdapter(ip, mac, at)
	var id uuid.UUID
	require.NoError(t, f.db.GetContext(f.ctx, &id, "SELECT id FROM hosts WHERE ip_address=$1", ip))
	got := f.evidence(id).Adapter
	assert.Equal(t, mac, got.MAC)
	assert.True(t, at.Equal(got.ObservedAt))
}

func TestAdapterMakerPrecedence(t *testing.T) {
	for _, mode := range []string{"randomized", "tied", "reversed", "discovery"} {
		t.Run(mode, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			const ip, mac = "192.0.2.89", "02:00:5e:00:53:89"
			id := f.host(ip)
			f.exec("UPDATE hosts SET mac_address=$1 WHERE id=$2", mac, id)
			at := time.Now().Truncate(time.Microsecond)
			if mode == "reversed" {
				f.scanAdapter(ip, mac, at)
			}
			_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
				IPAddress: ip, MACAddress: mac, Vendor: "Example Devices",
				Method: "arp", Status: "up", SweepStarted: at,
			}, "192.0.2.0/24", nil, false)
			require.NoError(t, err)
			if mode == "randomized" {
				at = at.Add(time.Millisecond)
			}
			if mode == "discovery" {
				_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
					IPAddress: ip, MACAddress: mac, Vendor: "Randomized MAC", Method: "arp", Status: "up",
				}, "192.0.2.0/24", nil, false)
				require.NoError(t, err)
				assert.Equal(t, "Example Devices", f.evidence(id).Vendor)
			} else if mode != "reversed" {
				f.scanAdapter(ip, mac, at)
			}
			assert.Equal(t, "Example Devices", f.evidence(id).Adapter.Vendor)
		})
	}
}

func TestLateSightingDuringFirstMAC(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	f.db.SetMaxOpenConns(5)
	const ip = "192.0.2.85"
	id := f.host(ip)
	read := f.read(time.Now().Truncate(time.Microsecond))
	read.MAC = "00:00:5e:00:53:85"
	tx, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var pid int
	require.NoError(t, tx.QueryRowContext(f.ctx,
		"UPDATE hosts SET mac_address=$1 WHERE id=$2 RETURNING pg_backend_pid()", read.MAC, id).Scan(&pid))
	done := make(chan error, 1)
	go func() {
		_, err := NewHostRepository(f.db).RecordLateSighting(f.ctx, ip, read)
		done <- err
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		return f.db.GetContext(f.ctx, &blocked,
			"SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))", pid) == nil && blocked
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	assert.True(t, read.ObservedAt.Equal(f.evidence(id).Adapter.ObservedAt))
}
