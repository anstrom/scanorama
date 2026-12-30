//go:build integration

package db

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// refreshFixture has one host whose evidence is read at the time read.
type refreshFixture struct {
	*retentionFixture
	hosts *HostRepository
	id    uuid.UUID
	ip    string
	read  time.Time
}

const refreshIP = "192.0.2.10"

func newRefreshFixture(t *testing.T) *refreshFixture {
	f := newMigratedRetentionFixture(t)
	f.db.SetMaxOpenConns(4) // a lock, two sessions that wait and the check that they do
	return &refreshFixture{
		retentionFixture: f, hosts: NewHostRepository(f.db), id: f.host(refreshIP), ip: refreshIP,
		read: time.Now().UTC().Truncate(time.Microsecond),
	}
}

func (f *refreshFixture) with(t *testing.T) *refreshFixture {
	g, base := *f, *f.retentionFixture
	base.t = t
	g.retentionFixture = &base
	return &g
}

// expiry is the first moment at which evidence of a time no longer counts.
func expiry(read time.Time) time.Time { return read.Add(identity.Policy{}.ObservationWindow()) }

func clock(at time.Time) func() time.Time { return func() time.Time { return at } }

// pass does what one pass of the reclassifier does at a time, and tells whether it
// changed anything.
func (f *refreshFixture) pass(at time.Time) bool {
	f.t.Helper()
	ids, err := f.hosts.ListInferableHostIDs(f.ctx)
	require.NoError(f.t, err)
	return f.refresh(ids, clock(at)) > 0
}

func (f *refreshFixture) refresh(ids []uuid.UUID, now func() time.Time) int {
	f.t.Helper()
	changed, busy, err := f.hosts.RefreshDeviceTypes(f.ctx, ids, now)
	require.NoError(f.t, err)
	require.Empty(f.t, busy)
	return changed
}

// inferred is everything stored about the device type of the host.
func (f *refreshFixture) inferred() (row struct {
	Type, Source, Evidence string
	Confidence             int
}) {
	f.t.Helper()
	require.NoError(f.t, f.db.QueryRowContext(f.ctx, `SELECT COALESCE(device_type, ''),
		COALESCE(device_type_source, ''), COALESCE(device_type_evidence::text, ''),
		COALESCE(device_type_confidence, -1)
		FROM hosts WHERE id = $1`, f.id).Scan(&row.Type, &row.Source, &row.Evidence, &row.Confidence))
	return row
}

// requireExplicit checks that the host has what a reclassification from nothing stores
// at the time.
func (f *refreshFixture) requireExplicit(at time.Time) {
	f.t.Helper()
	got := f.inferred()
	f.exec(clearDeviceTypeSQL, "{"+f.id.String()+"}")
	f.refresh([]uuid.UUID{f.id}, clock(at))
	require.Equal(f.t, f.inferred(), got)
}

func (f *refreshFixture) phone(at time.Time) {
	f.t.Helper()
	f.model("iPhone15,4", at)
}

func (f *refreshFixture) model(model string, at time.Time) {
	f.t.Helper()
	snapshot, err := f.hosts.MDNSSnapshot(f.ctx)
	require.NoError(f.t, err)
	requireHeld(f.t)(f.hosts.UpdateMDNSInfo(f.ctx, f.id, IPAddr{IP: net.ParseIP(f.ip)},
		MDNSInfo{Model: model, Snapshot: snapshot, ObservedAt: at}))
}

func (f *refreshFixture) name(name string, at time.Time) {
	f.t.Helper()
	snapshot, err := f.hosts.MDNSSnapshot(f.ctx)
	require.NoError(f.t, err)
	requireHeld(f.t)(f.hosts.UpdateMDNSInfo(f.ctx, f.id, IPAddr{IP: net.ParseIP(f.ip)},
		MDNSInfo{Name: name, Snapshot: snapshot, ObservedAt: at}))
}

func (f *refreshFixture) titled(title string, at time.Time) {
	f.t.Helper()
	b := plainBanner(f.id, webPort, "http")
	b.HTTPTitle, b.Read = &title, f.retentionFixture.read(at)
	requireHeld(f.t)(NewBannerRepository(f.db).UpsertPortBanner(f.ctx, f.ip, b))
}

// script stores a title that nmap read.
func (f *refreshFixture) script(title string, at time.Time) {
	f.t.Helper()
	b := plainBanner(f.id, webPort, "http")
	b.HTTPTitle, b.Read = &title, f.retentionFixture.read(at)
	requireHeld(f.t)(NewBannerRepository(f.db).UpsertNSEPortData(f.ctx, f.ip, b))
}

func (f *refreshFixture) sysName(name string, at time.Time) {
	f.t.Helper()
	requireHeld(f.t)(NewSNMPRepository(f.db).UpsertSNMPData(f.ctx, f.ip,
		&HostSNMPData{HostID: f.id, SysName: &name, Read: f.retentionFixture.read(at)}))
}

func (f *refreshFixture) detectOS(name string, at time.Time) {
	f.t.Helper()
	accuracy := 100
	var family *string
	if name != "" {
		family = new("Windows")
	}
	requireHeld(f.t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(at), &Host{
		ID: f.id, OSFamily: family, OSName: &name, OSDetectedAt: &at, OSConfidence: &accuracy,
		OSDetails: JSONB(`{"open_and_closed_tcp":true}`),
	}))
}

func (f *refreshFixture) update(input UpdateHostInput) {
	f.t.Helper()
	_, err := f.hosts.UpdateHost(f.ctx, f.id, input)
	require.NoError(f.t, err)
}

func (f *refreshFixture) scanned(port int, state string, at time.Time) {
	f.t.Helper()
	require.True(f.t, f.store(f.id, f.ip, f.retentionFixture.read(at), PortScan{Port: port, State: state}))
}

// Every kind of evidence with an age, as the only one, ends the type that it gave.
func TestDeviceTypeRefresh_SoleEvidenceExpires(t *testing.T) {
	f := newRefreshFixture(t)
	for name, tc := range map[string]struct {
		observe func(f *refreshFixture)
		want    devicetype.Type
	}{
		"detected OS": {
			func(f *refreshFixture) { f.detectOS("Microsoft Windows Server 2019", f.read) }, devicetype.Server,
		},
		"model": {func(f *refreshFixture) { f.phone(f.read) }, devicetype.Phone},
		"service": {func(f *refreshFixture) {
			snapshot, err := f.hosts.MDNSSnapshot(f.ctx)
			require.NoError(f.t, err)
			requireHeld(f.t)(f.hosts.SaveMDNSServices(f.ctx, f.ip, snapshot, f.read,
				[]MDNSService{{Type: "_ipp._tcp", Port: 631}}))
		}, devicetype.Printer},
		"mDNS name": {func(f *refreshFixture) { f.name(mdnsNasName, f.read) }, devicetype.NAS},
		"SNMP":      {func(f *refreshFixture) { f.snmp(f.id, f.ip, f.read) }, devicetype.NAS},
		"title":     {func(f *refreshFixture) { f.titled(nasTitle, f.read) }, devicetype.NAS},
		"open port": {func(f *refreshFixture) { f.scanned(8006, PortStateOpen, f.read) }, devicetype.Hypervisor},
	} {
		t.Run(name, func(t *testing.T) {
			f := f.with(t)
			f.exec(`DELETE FROM hosts`)
			f.id = f.host(f.ip)
			tc.observe(f)
			f.refresh([]uuid.UUID{f.id}, clock(f.read))
			require.Equal(t, string(tc.want), f.inferred().Type)

			assert.False(t, f.pass(expiry(f.read).Add(-time.Microsecond)), "it still counts")
			require.Equal(t, string(tc.want), f.inferred().Type)

			assert.True(t, f.pass(expiry(f.read)))
			got := f.inferred()
			assert.Equal(t, "unknown", got.Type)
			assert.Equal(t, "inferred", got.Source)
			assert.Zero(t, got.Confidence)
			assert.Equal(t, "[]", got.Evidence)
			f.requireExplicit(expiry(f.read))
			assert.False(t, f.pass(expiry(f.read).Add(time.Hour)), "nothing is left to expire")
		})
	}
}

// Evidence of its own keeps the type, with only what still supports it.
func TestDeviceTypeRefresh_IndependentEvidenceStays(t *testing.T) {
	f := newRefreshFixture(t)
	first, later := f.read.Add(-time.Hour), f.read
	f.scanned(8006, PortStateOpen, first)
	f.titled("pve - Proxmox Virtual Environment", later)
	f.refresh([]uuid.UUID{f.id}, clock(later))
	both := f.inferred()
	require.Equal(t, "hypervisor", both.Type)

	require.True(t, f.pass(expiry(first)))
	one := f.inferred()
	assert.Equal(t, "hypervisor", one.Type)
	assert.Less(t, one.Confidence, both.Confidence)
	assert.NotContains(t, one.Evidence, "8006")
	f.requireExplicit(expiry(first))

	require.False(t, f.pass(expiry(later).Add(-time.Microsecond)))
	require.True(t, f.pass(expiry(later)))
	assert.Equal(t, "unknown", f.inferred().Type)
}

// Evidence can end at any time. Nothing refreshes the host here, as when the process
// stops right after it stored the change.
func TestDeviceTypeRefresh_WithdrawnEvidence(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`DELETE FROM hosts`)
	const spare, mac, otherMAC = "192.0.2.90", "02:00:00:00:00:0a", "02:00:00:00:00:0b"
	// readWith gives the title the MAC that answered.
	readWith := func(f *refreshFixture, mac string) {
		f.exec(`UPDATE port_banners SET origin = ROW((origin).address, $2::macaddr, (origin).observed_at,
			address_period((origin).address))::evidence_origin WHERE host_id = $1`, f.id, mac)
	}
	// open makes the port open after the title was read, so that only the time of a
	// closure tells that the title is outdated. It was closed before, so that the time
	// counts and not that there is one.
	open := func(f *refreshFixture) {
		f.scanned(webPort, PortStateClosed, f.read.Add(-time.Minute))
		f.scanned(webPort, PortStateOpen, f.read.Add(100*time.Millisecond))
	}
	for i, tc := range []struct {
		name     string
		withdraw func(f *refreshFixture)
		before   func(f *refreshFixture)
	}{
		{"port closed", func(f *refreshFixture) { f.scanned(webPort, PortStateClosed, f.read.Add(time.Second)) }, open},
		{"late report of a closure before the port opened again", func(f *refreshFixture) {
			f.scanned(webPort, PortStateClosed, f.read)
		}, open},
		{"closure imported", func(f *refreshFixture) {
			_, err := NewIdentityRepository(f.db).Host(f.ctx, f.id, &identity.Observation{
				Subject:    identity.Subject{Address: f.ip, Port: webPort, Transport: ProtocolTCP},
				ObservedAt: time.Now(), State: PortStateClosed,
			})
			require.NoError(f.t, err)
		}, open},
		{"address retired", func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, f.id)
		}, nil},
		{"address changed", func(f *refreshFixture) {
			period := f.count(`SELECT address_period($1::inet)`, f.ip)
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, f.id, spare)
			// The periods of two addresses can have the same number.
			f.exec(`UPDATE address_periods SET period = $2 WHERE ip_address = $1::inet`, spare, period)
		}, nil},
		{"moved away and back", func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, f.id, spare)
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, f.id, f.ip)
		}, nil},
		{"MAC replaced", func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, f.id, otherMAC)
		}, nil},
		{"first MAC is not the one that was read", func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, f.id, otherMAC)
		}, func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET mac_address = NULL WHERE id = $1`, f.id)
			readWith(f, mac)
		}},
		{"no longer a floating address", func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET is_vip = false WHERE id = $1`, f.id)
		}, func(f *refreshFixture) {
			f.exec(`UPDATE hosts SET is_vip = true WHERE id = $1`, f.id)
			readWith(f, otherMAC)
		}},
		{"MAC conflict", func(f *refreshFixture) {
			f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, $2)`, f.id, otherMAC)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := f.with(t)
			f.ip = net.IPv4(192, 0, 2, byte(20+i)).String()
			f.id = f.host(f.ip)
			t.Cleanup(func() { f.exec(`DELETE FROM hosts WHERE id = $1`, f.id) })
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, f.id, mac)
			f.titled(nasTitle, f.read)
			if tc.before != nil {
				tc.before(f)
			}
			now := f.read.Add(time.Minute)
			f.refresh([]uuid.UUID{f.id}, clock(now))
			require.Equal(t, "nas", f.inferred().Type)
			require.False(t, f.pass(now), "nothing happened yet")

			tc.withdraw(f)
			assert.True(t, f.pass(now))
			assert.Equal(t, "unknown", f.inferred().Type)
			assert.False(t, f.pass(now))
			f.requireExplicit(now)
		})
	}
}

// A read can end evidence too, without any closure: only the latest value counts. A
// second one of the same time replaces the first.
func TestDeviceTypeRefresh_ReplacedEvidence(t *testing.T) {
	f := newRefreshFixture(t)
	first := f.read.Add(-time.Minute)
	for name, tc := range map[string]struct {
		observe, replace func(f *refreshFixture, at time.Time)
	}{
		"port state": {
			func(f *refreshFixture, at time.Time) { f.scanned(8006, PortStateOpen, at) },
			func(f *refreshFixture, at time.Time) {
				state := "filtered"
				if at.Equal(first) {
					state = PortStateClosed // at equal times closed wins over open, open over filtered
				}
				f.scanned(8006, state, at)
			},
		},
		"title": {
			func(f *refreshFixture, at time.Time) { f.titled(nasTitle, at) },
			func(f *refreshFixture, at time.Time) { f.titled("Welcome", at) },
		},
		"title of nmap": {
			func(f *refreshFixture, at time.Time) { f.script(nasTitle, at) },
			func(f *refreshFixture, at time.Time) { f.script("Welcome", at) },
		},
		"mDNS name": {
			func(f *refreshFixture, at time.Time) { f.name(mdnsNasName, at) },
			func(f *refreshFixture, at time.Time) { f.name("welcome.local", at) },
		},
		"model": {
			func(f *refreshFixture, at time.Time) { f.phone(at) },
			func(f *refreshFixture, at time.Time) { f.model("Example1,1", at) },
		},
		"SNMP": {
			func(f *refreshFixture, at time.Time) { f.snmp(f.id, f.ip, at) },
			func(f *refreshFixture, at time.Time) { f.sysName("welcome", at) },
		},
	} {
		for when, at := range map[string]time.Time{"later": f.read, "at the same time": first} {
			t.Run(name+" "+when, func(t *testing.T) {
				f := f.with(t)
				f.exec(`DELETE FROM hosts`)
				f.id = f.host(f.ip)
				tc.observe(f, first)
				// The larger observation ID wins an mDNS tie. Give the first
				// answer the lowest ID so the second one really replaces it.
				if at.Equal(first) && (name == "mDNS name" || name == "model") {
					f.exec(`UPDATE identity_observations SET id = $1 WHERE host_id = $2`, uuid.Nil, f.id)
				}
				f.refresh([]uuid.UUID{f.id}, clock(f.read))
				require.NotEqual(t, "unknown", f.inferred().Type)
				require.False(t, f.pass(f.read), "nothing happened yet")

				tc.replace(f, at)
				assert.True(t, f.pass(f.read))
				assert.Equal(t, "unknown", f.inferred().Type)
				assert.False(t, f.pass(f.read))
				f.requireExplicit(f.read)
			})
		}
	}
}

// Removing a signal or replacing an OS detection can leave a stale type.
func TestDeviceTypeRefresh_RemovedInputs(t *testing.T) {
	f := newRefreshFixture(t)
	nas, none := "diskstation", ""
	vendor := "Synology Incorporated"
	custom := func(f *refreshFixture, name *string) {
		_, err := f.hosts.UpdateCustomName(f.ctx, f.id, name)
		require.NoError(f.t, err)
	}
	for name, tc := range map[string]struct{ add, remove func(f *refreshFixture) }{
		"hostname": {
			func(f *refreshFixture) { f.update(UpdateHostInput{Hostname: &nas}) },
			func(f *refreshFixture) { f.update(UpdateHostInput{Hostname: &none}) },
		},
		"custom name": {
			func(f *refreshFixture) { custom(f, &nas) },
			func(f *refreshFixture) { custom(f, nil) },
		},
		"vendor": {
			func(f *refreshFixture) { f.update(UpdateHostInput{Vendor: &vendor}) },
			func(f *refreshFixture) { f.update(UpdateHostInput{Vendor: &none}) },
		},
		"OS": {
			func(f *refreshFixture) { f.detectOS("Microsoft Windows Server 2019", f.read.Add(-time.Minute)) },
			func(f *refreshFixture) { f.detectOS("", f.read) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := f.with(t)
			f.exec(`DELETE FROM hosts`)
			f.id = f.host(f.ip)
			require.True(t, f.pass(f.read))
			require.Equal(t, "unknown", f.inferred().Type)
			tc.add(f)
			require.True(t, f.pass(f.read))
			require.NotEqual(t, "unknown", f.inferred().Type)
			tc.remove(f)
			assert.True(t, f.pass(f.read))
			assert.Equal(t, "unknown", f.inferred().Type)
			f.requireExplicit(f.read)
		})
	}
}

func TestDeviceTypeRefresh_ObservationWindow(t *testing.T) {
	f := newRefreshFixture(t)
	window := func(days int) *refreshFixture {
		g := *f
		g.hosts = NewHostRepository(f.db.WithObservationMaxAge(time.Duration(days*day) * time.Hour))
		return &g
	}
	f.titled(nasTitle, f.read.Add(-10*day*time.Hour))
	for _, step := range []struct {
		days int
		want string
	}{{30, "nas"}, {7, "unknown"}, {14, "nas"}} {
		assert.True(t, window(step.days).pass(f.read), "%d days", step.days)
		assert.Equal(t, step.want, f.inferred().Type, "%d days", step.days)
	}
}

// A conflict that ends without a refresh, as when a gateway confirms the MAC, brings
// the evidence back.
func TestDeviceTypeRefresh_EndedConflict(t *testing.T) {
	f := newRefreshFixture(t)
	f.titled(nasTitle, f.read)
	f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, '02:00:00:00:00:0b')`, f.id)
	f.refresh([]uuid.UUID{f.id}, clock(f.read))
	require.Equal(t, "unknown", f.inferred().Type)
	f.exec(`DELETE FROM host_mac_conflicts WHERE host_id = $1`, f.id)
	assert.True(t, f.pass(f.read))
	assert.Equal(t, "nas", f.inferred().Type)
}

// A pass needs no notice of what made a type outdated, such as other rules.
func TestDeviceTypeRefresh_OutdatedType(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`UPDATE hosts SET vendor = 'Synology Incorporated' WHERE id = $1`, f.id)
	f.pass(f.read)
	want := f.inferred()
	require.Equal(t, "nas", want.Type)
	for name, change := range map[string]string{
		"type":                "device_type = 'camera'",
		"confidence":          "device_type_confidence = 1",
		"no confidence":       "device_type_confidence = NULL",
		"evidence":            `device_type_evidence = '[{"source": "vendor", "detail": "Other", "points": 60}]'`,
		"unreadable evidence": `device_type_evidence = '{"source": "vendor"}'`,
		"no evidence":         "device_type_evidence = NULL",
		"never classified":    "device_type_source = NULL",
	} {
		f.exec(`UPDATE hosts SET `+change+` WHERE id = $1`, f.id)
		assert.True(t, f.pass(f.read), name)
		assert.Equal(t, want, f.inferred(), name)
		assert.False(t, f.pass(f.read), name)
	}
	for _, source := range []string{"manual", "confirmed"} {
		f.exec(`UPDATE hosts SET device_type = 'camera', device_type_source = $2 WHERE id = $1`, f.id, source)
		ids, err := f.hosts.ListInferableHostIDs(f.ctx)
		require.NoError(t, err)
		assert.Empty(t, ids)
		assert.Zero(t, f.refresh([]uuid.UUID{f.id}, clock(f.read)))
		assert.Equal(t, "camera", f.inferred().Type, source)
	}
}

// hold locks the host until the returned function is called.
func (f *refreshFixture) hold() (release func()) {
	f.t.Helper()
	holder, err := f.db.BeginTx(f.ctx)
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = holder.Rollback() })
	_, err = holder.ExecContext(f.ctx, `SELECT 1 FROM hosts WHERE id = $1 FOR UPDATE`, f.id)
	require.NoError(f.t, err)
	return func() { require.NoError(f.t, holder.Rollback()) }
}

func TestDeviceTypeRefresh_UnchangedHostIsOnlyRead(t *testing.T) {
	f := newRefreshFixture(t)
	f.titled(nasTitle, f.read)
	version := func() (xmin string) {
		require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT xmin::text FROM hosts WHERE id = $1`, f.id).Scan(&xmin))
		return xmin
	}
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	stored := version()
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	require.Equal(t, stored, version(), "written")

	release := f.hold() // also leaves a mark on the row
	defer release()
	stored = version()
	assert.False(t, f.pass(f.read), "a host that is held shows as busy once a pass wants to lock it")
	assert.Equal(t, stored, version())
}

// One host with evidence that cannot be read fails its batch, but not alone.
func TestDeviceTypeRefresh_UnreadableHost(t *testing.T) {
	f := newRefreshFixture(t)
	good, bad := f.id, f.host("192.0.2.11")
	f.exec(`UPDATE hosts SET vendor = 'Synology Incorporated'`)
	f.exec(`INSERT INTO identity_observations
		(host_id, observed_at, address, port, transport, state, source, evidence, period)
		VALUES ($1, now(), '192.0.2.11', 0, '', 'collected', 'mdns.device', '[1]', 0)`, bad)
	_, _, err := f.hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{good, bad}, time.Now)
	require.Error(t, err)
	assert.Empty(t, f.inferred().Type, "a batch is stored whole or not at all")
	_, _, err = f.hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{bad}, time.Now)
	require.Error(t, err)
	f.refresh([]uuid.UUID{good}, time.Now)
	assert.Equal(t, "nas", f.inferred().Type)
}

// waiting returns once a session of this database waits for a lock while it runs a
// statement that contains text.
func (f *refreshFixture) waiting(text string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		return f.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock' AND position($1 IN query) > 0 AND pid <> pg_backend_pid()`, text) > 0
	}, 10*time.Second, 5*time.Millisecond, "nothing waits in %s", text)
}

// gated starts refresh and runs change while it is reading the host.
func (f *refreshFixture) gated(refresh func() error, change func()) {
	f.t.Helper()
	gate, err := f.db.BeginTx(f.ctx)
	require.NoError(f.t, err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(f.ctx, `LOCK TABLE port_banners IN ACCESS EXCLUSIVE MODE`)
	require.NoError(f.t, err)
	refreshed := make(chan error, 1)
	go func() { refreshed <- refresh() }()
	// pg_stat_activity truncates long queries before the banner join.
	// Check the blocked relation directly.
	require.Eventually(f.t, func() bool {
		return f.count(`SELECT count(*) FROM pg_locks WHERE NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'port_banners'::regclass`) > 0
	}, 10*time.Second, 5*time.Millisecond, "nothing waits for port_banners")
	change()
	require.NoError(f.t, gate.Rollback())
	require.NoError(f.t, <-refreshed)
}

// during runs change while a refresh at a time has the host and has not stored anything
// yet. blocked is part of the statement in which change has to wait for the refresh.
func (f *refreshFixture) during(at time.Time, blocked string, change func(ctx context.Context) error) {
	f.t.Helper()
	changed := make(chan error, 1)
	f.gated(func() error {
		_, err := f.hosts.refreshDeviceTypes(f.ctx, []uuid.UUID{f.id}, clock(at), lockFreeForDeviceTypeSQL)
		return err
	}, func() {
		go func() { changed <- change(f.ctx) }()
		f.waiting(blocked)
	})
	require.NoError(f.t, <-changed)
}

// A pass reads its hosts without holding them. What is stored after that and before it
// locks a host counts, and not what it read.
func TestDeviceTypeRefresh_ChangedAfterTheFirstRead(t *testing.T) {
	f := newRefreshFixture(t)
	old := f.read.Add(-identity.Policy{}.ObservationWindow())
	camera := devicetype.Camera
	var saved chan error
	for name, tc := range map[string]struct {
		change func()
		want   [2]string
	}{
		"newer reply": {func() { f.phone(f.read) }, [2]string{"phone", "inferred"}},
		"user's choice": {func() {
			// The post-commit score refresh also reads the gated banner table.
			// Let the gate open as soon as the manual choice is visible.
			saved = make(chan error, 1)
			go func() {
				h, err := f.hosts.SetManualDeviceType(f.ctx, f.id, &camera, "")
				if err == nil {
					assert.Positive(t, h.KnowledgeScore)
				}
				saved <- err
			}()
			require.Eventually(t, func() bool {
				return f.inferred().Source == "manual"
			}, 10*time.Second, 5*time.Millisecond)
		}, [2]string{"camera", "manual"}},
	} {
		f.exec(`DELETE FROM hosts`)
		f.id = f.host(f.ip)
		f.phone(old)
		f.refresh([]uuid.UUID{f.id}, clock(old))
		require.Equal(t, "phone", f.inferred().Type)
		f.gated(func() error {
			changed, busy, err := f.hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{f.id}, clock(f.read))
			assert.Zero(t, changed, name)
			assert.Empty(t, busy, name)
			return err
		}, tc.change)
		if saved != nil {
			require.NoError(t, <-saved)
			saved = nil
		}
		got := f.inferred()
		assert.Equal(t, tc.want, [2]string{got.Type, got.Source}, name)
	}
}

func TestDeviceTypeRefresh_ManualSaveMeanwhile(t *testing.T) {
	f := newRefreshFixture(t)
	f.phone(f.read)
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	camera := devicetype.Camera
	f.during(expiry(f.read), "device_type_source = 'manual'", func(ctx context.Context) error {
		_, err := f.hosts.SetManualDeviceType(ctx, f.id, &camera, "")
		return err
	})
	got := f.inferred()
	assert.Equal(t, [2]string{"camera", "manual"}, [2]string{got.Type, got.Source})
	assert.False(t, f.pass(expiry(f.read)))
}

// A choice that is being saved when a refresh starts makes the refresh wait, and stays.
func TestDeviceTypeRefresh_ManualSaveBefore(t *testing.T) {
	f := newRefreshFixture(t)
	f.phone(f.read)
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	save, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = save.Rollback() }()
	_, err = save.ExecContext(f.ctx, `UPDATE hosts SET device_type = 'camera', device_type_source = 'manual'
		WHERE id = $1`, f.id)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- f.hosts.ReclassifyDeviceType(f.ctx, f.id) }()
	f.waiting("FOR NO KEY UPDATE")
	require.NoError(t, save.Commit())
	assert.ErrorContains(t, <-done, "manual")
	assert.Equal(t, "camera", f.inferred().Type)
}

// A user confirms the type they see, which the refresh is about to replace.
func TestDeviceTypeRefresh_ConfirmMeanwhile(t *testing.T) {
	f := newRefreshFixture(t)
	f.phone(f.read)
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	f.during(expiry(f.read), "device_type_source = 'confirmed'", func(ctx context.Context) error {
		_, err := f.hosts.ConfirmDeviceType(ctx, f.id, devicetype.Phone)
		assert.ErrorContains(t, err, "no inferred device type to confirm")
		return nil
	})
	assert.Equal(t, [2]string{"unknown", "inferred"}, [2]string{f.inferred().Type, f.inferred().Source})
}

// The refresh has read that the model expired when a new reply arrives. The reply is
// stored after the refresh, and its own refresh sees it.
func TestDeviceTypeRefresh_NewerObservationMeanwhile(t *testing.T) {
	f := newRefreshFixture(t)
	old := f.read.Add(-identity.Policy{}.ObservationWindow())
	f.phone(old)
	f.refresh([]uuid.UUID{f.id}, clock(old))
	require.Equal(t, "phone", f.inferred().Type)
	snapshot, err := f.hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	f.during(f.read, "evidence_owner", func(ctx context.Context) error {
		_, err := f.hosts.UpdateMDNSInfo(ctx, f.id, IPAddr{IP: net.ParseIP(f.ip)},
			MDNSInfo{Model: "iPhone15,4", Snapshot: snapshot, ObservedAt: f.read})
		if err != nil {
			return err
		}
		return f.hosts.RefreshDeviceType(ctx, f.id)
	})
	assert.Equal(t, "phone", f.inferred().Type)
}

// A refresh waits for a host that gets a new reply. It has to look at the clock after
// that, or the reply lies in its future.
func TestDeviceTypeRefresh_ClockIsReadAfterTheLock(t *testing.T) {
	f := newRefreshFixture(t)
	f.phone(f.read)
	f.refresh([]uuid.UUID{f.id}, clock(f.read))
	release := f.hold()

	released := make(chan time.Time, 1)
	done := make(chan error, 1)
	go func() {
		_, err := f.hosts.refreshDeviceTypes(f.ctx, []uuid.UUID{f.id}, func() time.Time {
			select {
			case at := <-released:
				return at
			default:
				return f.read.Add(-time.Minute) // before the lock
			}
		}, lockForDeviceTypeSQL)
		done <- err
	}()
	f.waiting("FOR NO KEY UPDATE")
	released <- f.read.Add(time.Minute)
	release()
	require.NoError(t, <-done)
	assert.Equal(t, "phone", f.inferred().Type)
}

// Of two passes at once, one leaves the hosts of the other alone and waits for none.
func TestDeviceTypeRefresh_TwoAtOnce(t *testing.T) {
	f := newRefreshFixture(t)
	f.phone(f.read)
	f.refresh([]uuid.UUID{f.id}, clock(f.read))
	release := f.hold()

	changed, busy, err := f.hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{f.id}, clock(expiry(f.read)))
	require.NoError(t, err)
	assert.Zero(t, changed)
	assert.Equal(t, []uuid.UUID{f.id}, busy)
	assert.Equal(t, "phone", f.inferred().Type)
	release()
	assert.True(t, f.pass(expiry(f.read)))
	assert.Equal(t, "unknown", f.inferred().Type)
}

// A failure that has nothing to do with a host ends a pass.
func TestDeviceTypeRefreshBroken(t *testing.T) {
	f := newRefreshFixture(t)
	unreadable := errors.New("unreadable evidence")
	assert.False(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, unreadable))
	assert.False(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, sanitizeDBError("save", &pq.Error{Code: "22P02"})))
	assert.True(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, sanitizeDBError("save", &pq.Error{Code: "53100"})),
		"disk full")
	assert.True(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, sanitizeDBError("save", &pq.Error{Code: "58030"})),
		"I/O error")
	f.exec(`ALTER TABLE port_definitions RENAME TO gone`)
	_, _, err := f.hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{f.id}, time.Now)
	require.Error(t, err)
	assert.True(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, err), "no host can be read")
	f.exec(`ALTER TABLE gone RENAME TO port_definitions`)
	require.NoError(t, f.db.Close())
	assert.True(t, f.hosts.DeviceTypeRefreshBroken(f.ctx, unreadable), "no connection")
}

func TestPrinterFingerprintOrder(t *testing.T) {
	for _, first := range []string{"printer", "fingerprint"} {
		t.Run(first, func(t *testing.T) {
			f := newRefreshFixture(t)
			printer := func() {
				snapshot, err := f.hosts.MDNSSnapshot(f.ctx)
				require.NoError(t, err)
				requireHeld(t)(f.hosts.SaveMDNSServices(f.ctx, f.ip, snapshot, f.read,
					[]MDNSService{{Type: "_ipp._tcp", Port: 631}}))
			}
			guess := func() {
				requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
					ID: f.id, OSName: new("Android 4.1.1"), OSFamily: new("Android"), OSConfidence: new(100),
					OSDetectedAt: &f.read, OSDetails: JSONB(`{"device_class":"phone","open_and_closed_tcp":true}`),
				}))
			}
			before, after := printer, guess
			if first == "fingerprint" {
				before, after = guess, printer
			}
			before()
			f.pass(f.read)
			after()
			for range 3 {
				f.pass(f.read)
				assert.Equal(t, "printer", f.inferred().Type)
				host, err := f.hosts.GetHost(f.ctx, f.id)
				require.NoError(t, err)
				assert.Nil(t, host.OSFamily)
			}
			f.exec(`UPDATE hosts SET device_type='phone', device_type_source='manual' WHERE id=$1`, f.id)
			f.pass(f.read)
			assert.Equal(t, "phone", f.inferred().Type)
			assert.Equal(t, "manual", f.inferred().Source)
		})
	}
}

func TestSMBClassificationIndependentOfFingerprint(t *testing.T) {
	f := newRefreshFixture(t)
	at := f.read.Add(-time.Minute)
	f.scanned(445, PortStateOpen, at)
	for _, tc := range []struct {
		name, method, family, match, details string
	}{
		{"SMB alone", "smb", "Windows", "Windows 10", `{"method":"smb"}`},
		{"exact", "nmap", "Android", "Android 11",
			`{"smb_os":"Windows 10","smb_family":"Windows","device_class":"phone","open_and_closed_tcp":true}`},
		{"unreliable", "nmap", "Android", "Android 11",
			`{"smb_os":"Windows 10","smb_family":"Windows","device_class":"phone","open_and_closed_tcp":false}`},
		{"empty attempt", "nmap", "", "", `{"method":"nmap"}`},
	} {
		at = at.Add(time.Second)
		t.Run(tc.name, func(t *testing.T) {
			g := f.with(t)
			host := &Host{ID: g.id, OSMethod: &tc.method, OSFamily: &tc.family, OSName: &tc.match,
				OSDetectedAt: &at, OSDetails: JSONB(tc.details)}
			if tc.match != "" {
				host.OSConfidence = new(100)
			}
			requireHeld(t)(g.hosts.UpdateDetectedOS(g.ctx, g.ip, g.retentionFixture.read(at), host))
			signals, err := g.hosts.DeviceTypeSignals(g.ctx, []uuid.UUID{g.id}, f.read)
			require.NoError(t, err)
			s := signals[g.id]
			require.Equal(t, "Windows 10", s.OSName)
			got := devicetype.Classify(s.Signals)
			assert.Equal(t, devicetype.Workstation, got.Type)
			assert.Contains(t, got.Evidence, devicetype.Evidence{
				Source: devicetype.EvidenceOSReport, Detail: "Windows 10", Points: 30,
			})
			g.pass(f.read)
			assert.Equal(t, "workstation", g.inferred().Type)
		})
	}
}
