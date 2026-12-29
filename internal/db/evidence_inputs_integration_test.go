//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An mDNS lookup does not replace what a later one stored while it waited for the host.
func TestWaitingMDNSLookupKeepsTheDisplay(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	f.db.SetMaxOpenConns(3) // the lock, the lookup that waits for it, and the check that it does
	const ip = "192.0.2.154"
	id, hosts := f.host(ip), NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	now := time.Now()

	tx, err := f.db.BeginTxx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, origin, held, err := lockEvidenceOwner(f.ctx, tx, id, ip, EvidenceRead{Snapshot: snapshot, ObservedAt: now})
	require.NoError(t, err)
	require.True(t, held)
	older := make(chan error, 1)
	go func() {
		_, err := hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)},
			MDNSInfo{Name: "old.local", Snapshot: snapshot, ObservedAt: now.Add(-time.Hour)})
		older <- err
	}()
	require.Eventually(t, func() bool {
		return f.count(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	}, 10*time.Second, 10*time.Millisecond, "the older lookup waits")
	_, err = tx.ExecContext(f.ctx, `INSERT INTO identity_observations
			(host_id, address, observed_at, state, source, evidence, probe_state, period)
		SELECT $1, (o).address, (o).observed_at, 'collected', $3, $4, 0, (o).period
		FROM (SELECT $2::evidence_origin AS o) r`,
		id, origin, mdnsNameSource, `[{"Source":"mdns.name","ParserRef":"","Value":"new.local"}]`)
	require.NoError(t, err)
	_, err = tx.ExecContext(f.ctx, `UPDATE hosts SET mdns_name = 'new.local' WHERE id = $1`, id)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-older)
	host, err := hosts.GetHost(f.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "new.local", *host.MDNSName)
}

// Only a typed hostname counts on its own. A copied answer has no lookup time
// or address period, so the classifier needs the original observation.
func TestHostnameOfAnAnswerDoesNotClassify(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	id := f.host("192.0.2.155")
	for source, counts := range map[string]bool{"mdns": false, "snmp": false, "ptr": false, "manual": true, "": false} {
		f.exec(`UPDATE hosts SET hostname = 'officejet-printer', hostname_source = NULLIF($2, '')
			WHERE id = $1`, id, source)
		assert.Equal(t, counts, len(f.signals(id).Hostnames) > 0, "source %q", source)
	}
}

// SNMP data comes from UDP 161. Only that port ends it.
func TestSNMPDataEndsWithItsPort(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.90"
	id := f.host(ip)
	now := time.Now().Truncate(time.Microsecond)
	closed := func(port int, transport string, at time.Time) {
		t.Helper()
		requireHeld(t)(NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, f.read(at), []*PortScan{
			{JobID: f.job("completed", 0, ""), Port: port, Protocol: transport, State: PortStateClosed}}))
	}
	counts := func() bool { return f.signals(id).SNMPSysDescr != "" }

	f.snmp(id, ip, now.Add(-time.Hour))
	closed(161, ProtocolTCP, now)
	closed(162, ProtocolUDP, now)
	closed(161, ProtocolUDP, now.Add(-2*time.Hour))
	assert.True(t, counts())
	closed(161, ProtocolUDP, now.Add(-time.Minute))
	assert.False(t, counts())
	f.snmp(id, ip, now)
	assert.True(t, counts(), "a later answer")
}

// Data without a known origin is kept and shown, but does not count. An answer
// that is stored late does not replace a newer one.
func TestSNMPDataOrigin(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.91"
	id := f.host(ip)
	repo := NewSNMPRepository(f.db)
	now := time.Now().Truncate(time.Microsecond)
	store := func(name string, read EvidenceRead) bool {
		t.Helper()
		saved, err := repo.UpsertSNMPData(f.ctx, ip,
			&HostSNMPData{HostID: id, SysName: &name, SysDescr: &name, Read: read})
		require.NoError(t, err)
		return saved
	}
	stored := func() string {
		t.Helper()
		data, err := repo.GetSNMPData(f.ctx, id)
		require.NoError(t, err)
		return *data.SysName
	}

	require.True(t, store("unknown", EvidenceRead{}))
	assert.Equal(t, "unknown", stored())
	assert.Empty(t, f.signals(id).SNMPSysDescr)

	require.True(t, store("known", f.read(now)))
	assert.Equal(t, "known", f.signals(id).SNMPSysDescr)
	assert.True(t, store("late", f.read(now.Add(-time.Hour))), "the answer is the host's")
	assert.True(t, store("unknown", EvidenceRead{}))
	assert.Equal(t, "known", stored())

	before := f.read(now.Add(time.Second))
	f.reclaim(id)
	assert.False(t, store("another device", before))
	assert.Equal(t, "known", stored())
	assert.Empty(t, f.signals(id).SNMPSysDescr)
}

// The latest mDNS name counts, at the time it was read. A lookup without a name,
// and one of unknown time, renew nothing.
func TestMDNSNameIsAnObservation(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.92"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	now := time.Now().Truncate(time.Microsecond)
	store := func(info MDNSInfo) {
		t.Helper()
		snapshot, err := hosts.MDNSSnapshot(f.ctx)
		require.NoError(t, err)
		info.Snapshot = snapshot
		requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, info))
	}
	names := func(at time.Time) []string {
		t.Helper()
		sig, err := hosts.DeviceTypeSignals(f.ctx, []uuid.UUID{id}, at)
		require.NoError(t, err)
		return sig[id].Hostnames
	}

	store(MDNSInfo{Name: "undated.local"})
	assert.Empty(t, names(now))
	store(MDNSInfo{Name: "new.local", ObservedAt: now.Add(-time.Hour)})
	store(MDNSInfo{Name: "old.local", ObservedAt: now.Add(-2 * time.Hour)})
	store(MDNSInfo{Model: macBookCode, ObservedAt: now})
	assert.Equal(t, []string{"new.local"}, names(now))
	assert.Equal(t, []string{"old.local"}, names(now.Add(-90*time.Minute)), "at that time")
	assert.Empty(t, names(now.Add(-time.Hour).Add(30*24*time.Hour)), "the window began with the name, not the model")
	assert.Empty(t, f.currentReplies(id)[id][1:], "the name is no reply")
}

// A name moves with its host record, and counts only at the address it was read at.
func TestMergeKeepsTheOriginOfNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		retire bool // the target left its address, so the merged host continues at the source's
	}{{"the target's address stays", false}, {"the source's address stays", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetentionFixture(t).migrate()
			const targetIP, sourceIP = "192.0.2.93", "192.0.2.94"
			target, source := f.host(targetIP), f.host(sourceIP)
			at := time.Now().Add(-time.Hour)
			f.observeWeb(source, sourceIP, at)
			if tc.retire {
				f.exec(`UPDATE hosts SET ip_vacated = true, status = 'gone' WHERE id = $1`, target)
			}
			_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
			require.NoError(t, err)
			snmp, name := f.hostInputs(target)
			assert.Equal(t, tc.retire, snmp)
			assert.Equal(t, tc.retire, name)
		})
	}
}

// Platform hints infer something from open ports, so the ports have the window of
// other evidence, in every query that lists hosts.
func TestPlatformPortsHaveTheWindow(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.95"
	id := f.host(ip)
	const day = 24 * time.Hour
	now := time.Now()
	f.scanned(id, ip, f.read(now.Add(-30*day-time.Minute)), 6443, "open")
	f.scanned(id, ip, f.read(now.Add(-30*day+time.Hour)), 10250, "open")
	f.scanned(id, ip, f.read(now), 22, "open")

	keys := func(database *DB) []string {
		t.Helper()
		hosts := NewHostRepository(database)
		detail, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		assert.Len(t, detail.Ports, 3, "all stay on display")
		list, _, err := hosts.ListHosts(f.ctx, &HostFilters{Status: HostStatusUp}, 0, 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, 3, list[0].OpenPorts)
		byID, err := hosts.ListHostsByID(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Len(t, byID, 1)
		assert.Equal(t, detail.OpenPortKeys, list[0].OpenPortKeys)
		assert.Equal(t, detail.OpenPortKeys, byID[0].OpenPortKeys)
		return detail.OpenPortKeys
	}
	assert.Equal(t, []string{"22/tcp", "10250/tcp"}, keys(f.db))
	assert.Equal(t, []string{"22/tcp"}, keys(f.db.WithObservationMaxAge(day)), "the configured age applies")
}

// A port stays in the service inventory when its record ended, but the record does
// not say what runs there now.
func TestServiceInventoryOfAnEndedRecord(t *testing.T) {
	now := time.Now().Truncate(time.Microsecond)
	service, product, version := "http", "Example Server", "1.2"
	for i, tc := range []struct {
		name  string
		after func(f *retentionFixture, id uuid.UUID, ip string)
		read  func(f *retentionFixture) EvidenceRead
		known bool
	}{
		{name: "a current record", known: true},
		{name: "the port found closed since", after: func(f *retentionFixture, _ uuid.UUID, ip string) {
			f.exec(`UPDATE address_ports SET closed_at = $2 WHERE ip_address = $1`, ip, now)
		}},
		{name: "another owner of the address", after: func(f *retentionFixture, id uuid.UUID, _ string) {
			f.reclaim(id)
		}},
		{name: "another address", after: func(f *retentionFixture, id uuid.UUID, _ string) {
			f.exec(`UPDATE hosts SET ip_address = '198.51.100.96' WHERE id = $1`, id)
		}},
		{name: "an unknown origin", read: func(*retentionFixture) EvidenceRead { return EvidenceRead{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetentionFixture(t).migrate()
			ip := net.IPv4(192, 0, 2, byte(100+i)).String()
			id := f.host(ip)
			read := f.read(now.Add(-time.Hour))
			if tc.read != nil {
				read = tc.read(f)
			}
			requireHeld(t)(NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, read, []*PortScan{{
				JobID: f.job("completed", 0, ""), Port: 8080, Protocol: ProtocolTCP, State: PortStateOpen,
				ServiceName: &service, ServiceProduct: &product, ServiceVersion: &version,
			}}))
			if tc.after != nil {
				tc.after(f, id, ip)
			}
			inventory := NewServiceInventoryRepository(f.db)
			groups, total, err := inventory.ListServices(f.ctx, &ServiceListFilters{}, 0, 10)
			require.NoError(t, err)
			require.EqualValues(t, 1, total, "the port stays listed")
			want := []string{"unknown", "", ""}
			if tc.known {
				want = []string{service, product, version}
			}
			assert.Equal(t, want, []string{groups[0].Service, groups[0].Product, groups[0].Version})
			assert.Equal(t, []string{"8080/tcp"}, groups[0].Ports)
			rows, _, err := inventory.ListServiceHosts(f.ctx, &ServiceHostFilters{Service: want[0]}, 0, 10)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, want[1], rows[0].Product)
		})
	}
}

// A result that is stored after a later scan's does not come after it in the history,
// which lists and the service inventory read in the order of scanned_at.
func TestLateResultIsNotTheLatest(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.97"
	id := f.host(ip)
	now := time.Now().Truncate(time.Microsecond)
	late := now.Add(-time.Hour)
	f.scanned(id, ip, f.read(now), 80, "closed")
	require.NoError(t, NewHostRepository(f.db).RecordPortScan(f.ctx, id, now, 1))
	f.scanned(id, ip, f.read(late), 80, "open")
	f.scanned(id, ip, f.read(late), 443, "open")

	host, err := NewHostRepository(f.db).GetHost(f.ctx, id)
	require.NoError(t, err)
	states := map[int]string{}
	for _, p := range host.Ports {
		states[p.Port] = p.State
	}
	assert.Equal(t, map[int]string{80: "closed", 443: "open"}, states)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM port_scans
		WHERE host_id=$1 AND port=443 AND scanned_at=$2`, id, late))
	open, closed := f.openAndClosed(id)
	assert.Equal(t, []int{443}, open)
	assert.Equal(t, []int{80}, closed)

	f.scanned(id, ip, f.read(now.Add(time.Minute)), 80, "open")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM port_scans WHERE host_id=$1 AND port=80
		AND state='open' AND scanned_at > now() - interval '5 minutes'`, id), "stored in time")
}
