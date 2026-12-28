//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scanOf returns the repository of a scan that begins now.
func scanOf(t *testing.T, database *DB, remote bool) *HostRepository {
	t.Helper()
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(t.Context())
	require.NoError(t, err)
	if remote {
		return repo.ForRemoteScan(snapshot, time.Now())
	}
	return repo.ForScan(snapshot, uuid.Nil)
}

func scanHere(t *testing.T, database *DB) *HostRepository { return scanOf(t, database, false) }

// macsOf returns the MAC of the host, its source and vendor, and its known MACs.
func macsOf(t *testing.T, database *DB, id uuid.UUID) (mac, source, vendor string, known []string) {
	t.Helper()
	require.NoError(t, database.QueryRowContext(t.Context(), `
		SELECT COALESCE(mac_address::text, ''), COALESCE(mac_source, ''), COALESCE(vendor, '')
		FROM hosts WHERE id = $1`, id).Scan(&mac, &source, &vendor))
	require.NoError(t, database.SelectContext(t.Context(), &known,
		`SELECT mac_address::text FROM host_known_macs WHERE host_id = $1 ORDER BY 1`, id))
	return mac, source, vendor, known
}

// A scan that sees the MAC of a host without one stores it, as discovery does, so
// that the next device to answer there can be told apart.
func TestScanWrite_LearnsTheFirstMAC(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	for _, remote := range []bool{false, true} {
		for _, tc := range []struct {
			name           string
			unknown, isVIP bool
		}{{name: "a new host", unknown: true}, {name: "a stored host"}, {name: "a floating address", isVIP: true}} {
			t.Run(tc.name+map[bool]string{true: ", scanned elsewhere"}[remote], func(t *testing.T) {
				id, ip := seedScanHost(t, database, HostStatusDown, true)
				if tc.unknown {
					_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id)
					require.NoError(t, err)
				}
				_, err := database.ExecContext(ctx, `UPDATE hosts SET is_vip = $2 WHERE id = $1`, id, tc.isVIP)
				require.NoError(t, err)

				host, err := scanOf(t, database, remote).UpsertForScan(ctx, ip, HostStatusUp, "",
					"BC:24:11:00:00:10", time.Now())

				require.NoError(t, err)
				require.NotNil(t, host.MACAddress, "the caller gets the MAC too")
				mac, source, vendor, known := macsOf(t, database, host.ID)
				assert.Equal(t, "bc:24:11:00:00:10", mac)
				assert.Equal(t, MACSourceARP, source)
				assert.NotEmpty(t, vendor)
				if tc.isVIP {
					assert.Empty(t, known, "the MAC of a floating address is that of its current node")
					return
				}
				assert.Equal(t, []string{"bc:24:11:00:00:10"}, known)
				_, err = scanOf(t, database, remote).UpsertForScan(ctx, ip, HostStatusUp, "",
					otherDeviceMAC, time.Now())
				require.ErrorIs(t, err, ErrHostHeld, "another device")
			})
		}
	}
}

// A scan stores a MAC only once: it neither replaces the one a host has nor
// clears it, and a value that is no MAC of a device is none.
func TestScanWrite_KeepsTheStoredMAC(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedScanHost(t, database, HostStatusDown, false)
	_, err := database.ExecContext(ctx, recordKnownMAC, id)
	require.NoError(t, err)
	for _, seen := range []string{"", scanWriteKnownMAC, "no MAC"} {
		_, err := scanHere(t, database).UpsertForScan(ctx, ip, HostStatusUp, "", seen, time.Now())
		require.NoError(t, err, seen)
		mac, _, _, _ := macsOf(t, database, id)
		assert.Equal(t, scanWriteMAC, mac, "after %q", seen)
	}
}

// A local scan that another device answers changes nothing on the host, and
// raises the conflict that discovery raises, so that an operator can tell whether
// the device got another network card.
func TestScanWrite_AnotherMACRaisesAConflict(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	repo := NewHostRepository(database)
	id, ip := seedScanHost(t, database, HostStatusDown, false)
	before := hostRow(t, database, id)

	for _, seen := range []string{otherDeviceMAC, otherDeviceMAC, "02:00:00:00:00:98"} {
		_, err := scanHere(t, database).UpsertForScanWithPTR(ctx, ip, HostStatusUp, "router.example.test", seen,
			time.Now())
		require.ErrorIs(t, err, ErrHostHeld)
	}
	assert.JSONEq(t, before, hostRow(t, database, id))
	conflicts, err := repo.GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	require.Len(t, conflicts, 2, "one for each MAC")
	for _, c := range conflicts {
		assert.NotEmpty(t, c.Vendor)
	}
	var sources []string
	require.NoError(t, database.SelectContext(ctx, &sources,
		`SELECT DISTINCT mac_source FROM host_mac_conflicts WHERE host_id = $1`, id))
	assert.Equal(t, []string{MACSourceARP}, sources)

	_, err = repo.ResolveHostMACConflict(ctx, id, "02:00:00:00:00:98", MACConflictActionSameHost)
	require.NoError(t, err)
	_, err = repo.ResolveHostMACConflict(ctx, id, otherDeviceMAC, MACConflictActionSameHost)
	require.NoError(t, err)
	_, err = scanHere(t, database).UpsertForScan(ctx, ip, HostStatusUp, "", otherDeviceMAC, time.Now())
	require.NoError(t, err, "accepted as the same device")
}

// What a scan saw before the host's MAC was replaced contradicts nothing.
func TestScanWrite_MACOfAnEndedPeriodIsNoConflict(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedScanHost(t, database, HostStatusDown, false)
	scan := scanHere(t, database)
	_, err := database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, otherDeviceMAC)
	require.NoError(t, err)

	_, err = scan.UpsertForScan(ctx, ip, HostStatusUp, "", scanWriteMAC, time.Now())

	require.ErrorIs(t, err, ErrHostHeld)
	conflicts, err := NewHostRepository(database).GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, conflicts)
}

// A report from elsewhere can be of another segment with the same addresses. It
// raises no conflict.
func TestRemoteScanWrite_RaisesNoConflict(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedScanHost(t, database, HostStatusDown, false)
	_, err := scanOf(t, database, true).UpsertForScan(ctx, ip, HostStatusUp, "", otherDeviceMAC, time.Now())
	require.ErrorIs(t, err, ErrHostHeld)
	conflicts, err := NewHostRepository(database).GetHostMACConflicts(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, conflicts)
}

// Learning the first MAC keeps the evidence of the period, unless a device with
// another MAC gave some of it: then nothing tells what is whose.
func TestFirstMACThatDisagreesBeginsAPeriod(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const mac = "02:00:00:00:00:0a"
	for i, tc := range []struct {
		name, seen string
		kept       bool
	}{{"unknown", "", true}, {"the same", mac, true}, {"another", "02:00:00:00:00:0b", false}} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := IPAddr{IP: []byte{192, 0, 2, byte(120 + i)}}
			id := g.host(ip.String())
			read := g.read(time.Now())
			read.MAC = tc.seen
			require.True(t, g.scanned(id, ip.String(), read, 9100, "open"))
			_, err := NewDiscoveryRepository(g.db).RecordDiscoveredHost(g.ctx, &DiscoveredHost{
				IPAddress: ip.String(), Status: HostStatusUp, Method: "arp", MACAddress: mac}, "", nil, false)
			require.NoError(t, err)
			open, _ := g.openAndClosed(id)
			assert.Equal(t, tc.kept, len(open) == 1)
			read = g.read(time.Now())
			read.MAC = mac
			require.True(t, g.scanned(id, ip.String(), read, 9100, "open"))
			open, _ = g.openAndClosed(id)
			assert.Len(t, open, 1, "seen again")
		})
	}
}
