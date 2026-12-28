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

// scanned stores what a scan of ip found, and reports whether the host owns it.
func (f *retentionFixture) scanned(id uuid.UUID, ip string, read EvidenceRead, port int, state string) bool {
	f.t.Helper()
	held, err := NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, read, []*PortScan{
		{JobID: f.job("completed", 0, ""), Port: port, Protocol: ProtocolTCP, State: state}})
	require.NoError(f.t, err)
	return held
}

// reclaim ends the current period of the host's address and begins the next one.
func (f *retentionFixture) reclaim(id uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
	f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
}

// openAndClosed are the port numbers the classifier gets.
func (f *retentionFixture) openAndClosed(id uuid.UUID) (open, closed []int) {
	f.t.Helper()
	sig := f.signals(id)
	open, closed = make([]int, 0, len(sig.OpenPorts)), make([]int, 0, len(sig.ClosedPorts))
	for _, p := range sig.OpenPorts {
		open = append(open, p.Number)
	}
	for _, p := range sig.ClosedPorts {
		closed = append(closed, p.Number)
	}
	return open, closed
}

// The state seen last decides, in whatever order the results are stored.
func TestListenerStateIsTheNewestObservation(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	now := time.Now().Truncate(time.Microsecond)
	for i, tc := range []struct {
		name         string
		store        func(g *retentionFixture, id uuid.UUID, ip string)
		open, closed []int
	}{
		{"an ended period stored late", func(g *retentionFixture, id uuid.UUID, ip string) {
			before := g.read(now)
			g.reclaim(id)
			g.scanned(id, ip, g.read(now), webPort, "closed")
			g.scanned(id, ip, before, webPort, "open")
		}, []int{}, []int{webPort}},
		{"an ended period at the same time", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now), webPort, "closed")
			g.reclaim(id)
			g.scanned(id, ip, g.read(now), webPort, "open")
			g.exec(`UPDATE port_scans SET state = state WHERE host_id = $1 AND state = 'closed'`, id)
			assert.Zero(g.t, g.count(`SELECT COUNT(*) FROM address_ports
				WHERE ip_address = $1::inet AND closed_at IS NOT NULL`, ip), "no closure in this period")
		}, []int{webPort}, []int{}},
		{"an older result stored late", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now), webPort, "closed")
			g.scanned(id, ip, g.read(now.Add(-time.Hour)), webPort, "open")
		}, []int{}, []int{webPort}},
		{"closed, then open at the same time", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now), webPort, "closed")
			g.scanned(id, ip, g.read(now), webPort, "open")
		}, []int{}, []int{webPort}},
		{"open, then closed at the same time", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now), webPort, "open")
			g.scanned(id, ip, g.read(now), webPort, "closed")
		}, []int{}, []int{webPort}},
		{"reopened", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now.Add(-time.Hour)), webPort, "closed")
			g.scanned(id, ip, g.read(now), webPort, "open")
		}, []int{webPort}, []int{}},
		{"filtered since", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now.Add(-time.Hour)), webPort, "open")
			g.scanned(id, ip, g.read(now), webPort, "filtered")
		}, []int{}, []int{}},
		{"an unknown time", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now.Add(-time.Hour)), webPort, "open")
			g.scanned(id, ip, g.read(time.Time{}), webPort, "closed")
			g.scanned(id, ip, g.read(now.Add(time.Hour)), webPort, "closed")
		}, []int{webPort}, []int{}},
		{"a pending MAC conflict", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.scanned(id, ip, g.read(now), webPort, "open")
			g.scanned(id, ip, g.read(now), 22, "closed")
			g.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, deviceB)
		}, []int{}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := []string{"192.0.2.30", "192.0.2.31", "192.0.2.32", "192.0.2.33",
				"192.0.2.34", "192.0.2.35", "192.0.2.36", "192.0.2.37", "192.0.2.38"}[i]
			id := g.host(ip)
			tc.store(&g, id, ip)
			open, closed := g.openAndClosed(id)
			assert.Equal(t, tc.open, open, "open")
			assert.Equal(t, tc.closed, closed, "closed")
		})
	}
}

// A merge keeps the state of the address that stays. What was found at the one
// that is given up says nothing about it, however late it was found.
func TestMergeKeepsTheListenersOfTheAddress(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const kept, left = "192.0.2.40", "192.0.2.41"
	target, source := f.host(kept), f.host(left)
	f.scanned(target, kept, f.read(time.Now().Add(-time.Hour)), webPort, "closed")
	f.scanned(source, left, f.read(time.Now()), webPort, "open")
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	open, closed := f.openAndClosed(target)
	assert.Empty(t, open)
	assert.Equal(t, []int{webPort}, closed)
}

// A scan result belongs to the address and the device that were scanned.
func TestScanResultOfAnotherOwner(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	now := time.Now()

	t.Run("the host took another address", func(t *testing.T) {
		g := *f
		g.t = t
		const scanned, adopted = "192.0.2.42", "192.0.2.43"
		target, source := g.host(scanned), g.host(adopted)
		read := g.read(now)
		g.certificate(source, adopted, webName, linkplayCA)
		g.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, target)
		_, err := NewHostRepository(g.db).MergeHosts(g.ctx, target, source)
		require.NoError(t, err)
		require.Len(t, g.evidence(target).Certificates, 1)

		read.ObservedAt = time.Now()
		assert.False(t, g.scanned(target, scanned, read, webPort, "closed"))
		assert.Len(t, g.evidence(target).Certificates, 1, "the port of the scanned address closed")
		assert.Zero(t, g.count(`SELECT COUNT(*) FROM port_scans WHERE host_id = $1`, target))
	})

	t.Run("another device answered", func(t *testing.T) {
		g := *f
		g.t = t
		const ip = "192.0.2.44"
		id := g.host(ip)
		g.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, deviceA)
		read := g.read(now)
		read.MAC = deviceB
		assert.False(t, g.scanned(id, ip, read, webPort, "open"))
		assert.Empty(t, g.signals(id).OpenPorts)
		read.MAC = deviceA
		assert.True(t, g.scanned(id, ip, read, webPort, "open"))
		assert.Len(t, g.signals(id).OpenPorts, 1)
	})
}

// importPort reports the state of a listener through the inventory import.
func (f *retentionFixture) importPort(
	id uuid.UUID, ip, transport string, port uint16, vhost, state string, at time.Time,
) {
	f.t.Helper()
	_, err := NewIdentityRepository(f.db).Host(f.ctx, id, &IdentityChange{Import: &identity.Observation{
		Subject: identity.Subject{Address: ip, Transport: transport, Port: int(port), VirtualHost: vhost},
		State:   state, ObservedAt: at,
	}})
	require.NoError(f.t, err)
}

// An imported closure ends evidence like one a scan found. It has no snapshot, so
// its time must lie in the current period of the address.
func TestImportedListenerState(t *testing.T) {
	f := newRetentionFixture(t).migrate()

	t.Run("closed", func(t *testing.T) {
		g := *f
		g.t = t
		const ip = "192.0.2.45"
		id := g.host(ip)
		g.observeWeb(id, ip, time.Now())
		o := g.reply(id, ip)
		g.storeReply(o, true)
		g.importPort(id, ip, "tcp", webPort, "", "closed", time.Now())
		port, mdns := g.eligible(id)
		assert.False(t, port)
		assert.True(t, mdns)
		_, closed := g.openAndClosed(id)
		assert.Equal(t, []int{webPort}, closed)
		g.importPort(id, ip, "udp", o.Target.Endpoint.Port(), "", "closed", time.Now())
		for _, reply := range g.currentReplies(id)[id] {
			assert.NotEqual(t, o.Source, reply.Source)
		}
		g.importPort(id, ip, "tcp", webPort, "", "open", time.Now())
		open, _ := g.openAndClosed(id)
		assert.Equal(t, []int{webPort}, open, "reopened, without a product")
		port, _ = g.eligible(id)
		assert.False(t, port, "what was read before the closure stays ended")
	})

	t.Run("a virtual host", func(t *testing.T) {
		g := *f
		g.t = t
		const ip = "192.0.2.46"
		id := g.host(ip)
		g.observeWeb(id, ip, time.Now())
		g.importPort(id, ip, "tcp", webPort, "git.example", "closed", time.Now())
		port, _ := g.eligible(id)
		assert.True(t, port, "one site closed, not the listener")
	})

	t.Run("not after the period began", func(t *testing.T) {
		g := *f
		g.t = t
		const ip = "192.0.2.47"
		id := g.host(ip)
		g.reclaim(id)
		var began time.Time
		require.NoError(t, g.db.GetContext(g.ctx, &began,
			`SELECT changed_at FROM address_periods WHERE ip_address = $1::inet`, ip))
		g.observeWeb(id, ip, began.Add(-time.Second))
		for _, at := range []time.Time{began.Add(-time.Microsecond), began} {
			g.importPort(id, ip, "tcp", webPort, "", "closed", at)
			_, closed := g.openAndClosed(id)
			assert.Empty(t, closed)
			port, _ := g.eligible(id)
			assert.True(t, port, "at %s, period began %s", at, began)
		}
		g.importPort(id, ip, "tcp", webPort, "", "closed", began.Add(time.Microsecond))
		port, _ := g.eligible(id)
		assert.False(t, port)
	})

	t.Run("a pending MAC conflict", func(t *testing.T) {
		g := *f
		g.t = t
		const ip = "192.0.2.48"
		id := g.host(ip)
		g.observeWeb(id, ip, time.Now())
		g.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, deviceB)
		g.importPort(id, ip, "tcp", webPort, "", "closed", time.Now())
		g.exec(`DELETE FROM host_mac_conflicts WHERE host_id = $1`, id)
		port, _ := g.eligible(id)
		assert.True(t, port)
		assert.Equal(t, 1, g.count(`SELECT COUNT(*) FROM identity_observations
			WHERE host_id = $1 AND source = 'inventory-import' AND period IS NULL`, id), "kept as history")
	})
}

// The platform of a host is inferred from the ports of the current period, in the
// list and in the details alike. The others stay visible as history.
func TestPlatformPortsAreOfTheCurrentPeriod(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	hosts := NewHostRepository(f.db)
	const ip, other = "192.0.2.49", "192.0.2.50"
	id := f.host(ip)
	for _, port := range []int{6443, 10250} {
		f.scanned(id, ip, f.read(time.Now()), port, "open")
	}
	f.scanned(id, ip, f.read(time.Now()), 22, "closed")
	keys := func() []string {
		t.Helper()
		list, _, err := hosts.ListHosts(f.ctx, &HostFilters{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		detail, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		assert.Len(t, detail.Ports, 3, "history")
		assert.ElementsMatch(t, list[0].OpenPortKeys, detail.OpenPortKeys)
		return list[0].OpenPortKeys
	}
	assert.ElementsMatch(t, []string{"6443/tcp", "10250/tcp"}, keys())
	f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, other)
	assert.Empty(t, keys())
	f.scanned(id, other, f.read(time.Now()), 6443, "open")
	assert.Equal(t, []string{"6443/tcp"}, keys())
}

// An mDNS reply belongs to the holder of the address when it was collected.
func TestMDNSReplyOfALaterOwner(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	hosts := NewHostRepository(f.db)
	const ip = "192.0.2.51"
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	id := f.host(ip)
	saved, err := hosts.SaveMDNSServices(f.ctx, ip, snapshot, time.Now(),
		[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: macBookCode}})
	require.NoError(t, err)
	assert.False(t, saved, "nobody held the address when browsing began")
	assert.Empty(t, f.signals(id).MDNSModel)

	// A lookup of the host itself follows the scan that created it.
	addr := IPAddr{IP: net.ParseIP(ip)}
	info := MDNSInfo{Model: macBookCode, Snapshot: snapshot, ObservedAt: time.Now()}
	requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, addr, info))
	assert.Equal(t, macBookCode, f.signals(id).MDNSModel)

	// Without a snapshot nothing tells which period it is of.
	f.reclaim(id)
	info.Snapshot = ""
	requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, addr, info))
	assert.Empty(t, f.signals(id).MDNSModel)
}

// A closure that nmap only summarized is stored for the KnownPorts. These include
// ports that no scan listed, if something was read from them.
func TestKnownPortsHaveEvidence(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.52"
	id := f.host(ip)
	f.certificate(id, ip, webName, linkplayCA)
	f.title(id, ip, 8080, nasTitle)
	reply := f.reply(id, ip)
	f.storeReply(reply, true)
	udp := int(reply.Target.Endpoint.Port())
	known := func() []KnownPort {
		t.Helper()
		ports, err := NewPortScanRepository(f.db).KnownPorts(f.ctx, id)
		require.NoError(t, err)
		return ports
	}
	want := []KnownPort{
		{Port: webPort, Protocol: "tcp"}, {Port: 8080, Protocol: "tcp"}, {Port: udp, Protocol: "udp"},
	}
	assert.Equal(t, want, known())
	f.scanned(id, ip, f.read(time.Now()), 8080, "closed")
	assert.Equal(t, want, known(), "a closed port stays known")
}

// When a port was last found open stays known when it is only filtered later, and
// when the scans are deleted. A choice of software on the port depends on it.
func TestListenerKeepsItsLastOpening(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	now := time.Now().UTC().Truncate(time.Microsecond)
	hour := func(n int) time.Time { return now.Add(time.Duration(n-10) * time.Hour) }
	type result struct {
		state string
		at    time.Time
	}
	for i, tc := range []struct {
		name           string
		results        []result
		opened, closed time.Time
	}{
		{"closed, open, filtered", []result{
			{"closed", hour(1)}, {"open", hour(2)}, {"filtered", hour(3)},
		}, hour(2), hour(1)},
		{"closed, filtered", []result{{"closed", hour(1)}, {"filtered", hour(2)}}, time.Time{}, hour(1)},
		{"stored late", []result{{"open", hour(3)}, {"open", hour(1)}, {"closed", hour(2)}}, hour(3), hour(2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := []string{"192.0.2.50", "192.0.2.51", "192.0.2.52"}[i]
			id := g.host(ip)
			for _, r := range tc.results {
				require.True(t, g.scanned(id, ip, g.read(r.at), webPort, r.state))
			}
			g.exec(`DELETE FROM port_scans WHERE host_id = $1`, id)
			times := func() (opened, closed time.Time) {
				var o, c *time.Time
				require.NoError(t, g.db.QueryRowContext(g.ctx,
					`SELECT opened_at, closed_at FROM address_ports WHERE ip_address = $1::inet`, ip).Scan(&o, &c))
				if o != nil {
					opened = o.UTC()
				}
				if c != nil {
					closed = c.UTC()
				}
				return opened, closed
			}
			opened, closed := times()
			assert.Equal(t, tc.opened, opened, "opened")
			assert.Equal(t, tc.closed, closed, "closed")

			g.reclaim(id)
			require.True(t, g.scanned(id, ip, g.read(now), webPort, "filtered"))
			opened, closed = times()
			assert.Zero(t, opened, "a new period")
			assert.Zero(t, closed, "a new period")
		})
	}
}
