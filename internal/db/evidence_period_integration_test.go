//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// observedAt sets the time of everything stored for the host, as a reader with
// another clock would have.
func (f *retentionFixture) observedAt(id uuid.UUID, at time.Time) {
	f.t.Helper()
	f.exec(`UPDATE port_banners SET origin.observed_at = $2 WHERE host_id = $1`, id, at)
	f.exec(`UPDATE certificates SET origin.observed_at = $2 WHERE host_id = $1`, id, at)
	f.exec(`UPDATE identity_observations SET observed_at = $2 WHERE host_id = $1 AND state = 'collected'`, id, at)
}

// retiredAt is when the host last left the address.
func (f *retentionFixture) retiredAt(id uuid.UUID, ip string) time.Time {
	f.t.Helper()
	var at time.Time
	require.NoError(f.t, f.db.GetContext(f.ctx, &at, `SELECT max(observed_at) FROM identity_observations
		WHERE host_id = $1 AND address = $2::inet AND state = 'retired'`, id, ip))
	return at
}

// The period in which a host holds an address decides, not the time: a clock that
// runs ahead does not carry evidence into the next period, and evidence and closures
// at the very time of the change belong to the period they were read in.
func TestEvidenceBelongsToTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const spare = "192.0.2.90"
	for i, tc := range []struct {
		name  string
		leave func(id uuid.UUID, ip string)
	}{
		{"vacated and reclaimed", func(id uuid.UUID, _ string) {
			f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
			f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
		}},
		{"moved away and back", func(id uuid.UUID, ip string) {
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, spare)
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, ip)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := []string{"192.0.2.91", "192.0.2.92"}[i]
			id := g.host(ip)
			g.observeWeb(id, ip, time.Now())
			tc.leave(id, ip)
			changed := g.retiredAt(id, ip)
			// The last one stays, so the new period has to replace what looks newer.
			for _, at := range []time.Time{changed, time.Now()} {
				g.observedAt(id, at)
				port, mdns := g.eligible(id)
				assert.False(t, port, "evidence of the ended period at %s", at)
				assert.False(t, mdns, "mDNS reply of the ended period at %s", at)
			}

			g.observeWeb(id, ip, changed)
			port, mdns := g.eligible(id)
			assert.True(t, port, "evidence of the new period at an equal timestamp")
			assert.True(t, mdns, "mDNS reply of the new period at an equal timestamp")
			g.listener(id, webPort, "closed", time.Now())
			port, _ = g.eligible(id)
			assert.False(t, port, "closed in the new period")
		})
	}
}

// A closure ends evidence of its own period only.
func TestClosureBelongsToTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.93"
	id := f.host(ip)
	f.observeWeb(id, ip, time.Now())
	at := time.Now().Truncate(time.Microsecond)
	scan := f.read(at)
	f.scanned(id, ip, scan, webPort, "closed")
	f.reclaim(id)
	f.observeWeb(id, ip, at)
	port, _ := f.eligible(id)
	assert.True(t, port, "the closure is of the ended period")

	// A late report of the ended period closes nothing in the new one.
	f.scanned(id, ip, scan, webPort, "closed")
	port, _ = f.eligible(id)
	assert.True(t, port, "a late report")
	f.listener(id, webPort, "closed", time.Now())
	port, _ = f.eligible(id)
	assert.False(t, port, "closed in this period")
}

// Port states count for the classifier only in the period they were found in.
func TestPortStateBelongsToTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.94"
	id := f.host(ip)
	ports := func() (open, closed int) {
		sig := f.signals(id)
		return len(sig.OpenPorts), len(sig.ClosedPorts)
	}
	f.listener(id, 9100, "open", time.Now())
	f.listener(id, 22, "closed", time.Now())
	open, closed := ports()
	assert.Equal(t, [2]int{1, 1}, [2]int{open, closed})

	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
	f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
	open, closed = ports()
	assert.Equal(t, [2]int{}, [2]int{open, closed}, "ports of the ended period")
	f.listener(id, 9100, "open", time.Now())
	open, closed = ports()
	assert.Equal(t, [2]int{1, 0}, [2]int{open, closed}, "found again")
}

// The snapshot of a scan proves the period, whatever the clocks say: nmap reports
// whole seconds, and an address can change hands while a scan runs.
func TestScanSnapshotProvesTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.99"
	id := f.host(ip)
	before := f.read(time.Now())
	f.reclaim(id)
	assert.False(t, f.scanned(id, ip, before, 9100, "open"), "the scan began in the ended period")
	assert.Empty(t, f.signals(id).OpenPorts)
	assert.True(t, f.scanned(id, ip, f.read(time.Now().Add(-time.Second)), 9100, "open"))
	assert.Len(t, f.signals(id).OpenPorts, 1, "the scan began in this period")
	assert.True(t, f.scanned(id, ip, EvidenceRead{ObservedAt: time.Now()}, 9101, "open"), "stored as history")
	assert.Len(t, f.signals(id).OpenPorts, 1, "nothing proves the period")
}

// TLS data of an ended period does not hold back what a port answers now, even
// when its time looks newer.
func TestTLSDataOfAnEndedPeriodIsReplaced(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.100"
	id := f.host(ip)
	banners, title := NewBannerRepository(f.db), "Old"
	f.certificate(id, ip, webName, linkplayCA)
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, plainBanner(id, 443, serviceNameHTTPS)))
	requireHeld(t)(banners.UpsertNSEPortData(f.ctx, ip, &PortBanner{HostID: id, Port: 443, Protocol: ProtocolTCP,
		HTTPTitle: &title, Read: f.read(time.Now())}))
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
	f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
	f.exec(`UPDATE port_banners SET script_origin.observed_at = now() + interval '1 minute' WHERE host_id = $1`, id)
	f.exec(`UPDATE certificates SET origin.observed_at = now() + interval '1 minute' WHERE host_id = $1`, id)

	grab := plainBanner(id, 443, "http")
	grab.Read = f.read(time.Now())
	replaced, err := banners.ReplaceTLSWithHTTP(f.ctx, ip, grab.Read.ObservedAt, grab)
	require.NoError(t, err)
	assert.Equal(t, TLSReplaced, replaced)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM certificates WHERE host_id = $1`, id))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM port_banners WHERE host_id = $1 AND script_title IS NOT NULL`, id))
}

// Another device can have another service on the port, so what was tried on the last
// one says nothing.
func TestExtendedProbeBelongsToTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, port = "192.0.2.102", 9000
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	status := func() ExtendedProbe {
		status, err := banners.ExtendedProbeStatus(f.ctx, id, ip, port)
		require.NoError(t, err)
		return status
	}
	before := f.read(time.Now())
	requireHeld(t)(banners.RecordExtendedProbe(f.ctx, id, ip, port, before, "https"))
	assert.Equal(t, ExtendedProbe{Done: true, Service: "https"}, status())
	f.exec(`UPDATE hosts SET mac_address = '02:00:00:00:00:0a' WHERE id = $1`, id)
	assert.True(t, status().Done, "the first MAC is no other device")
	f.reclaim(id)
	assert.Equal(t, ExtendedProbe{}, status(), "the period ended")

	held, err := banners.RecordExtendedProbe(f.ctx, id, ip, port, before, "https")
	require.NoError(t, err)
	assert.False(t, held)
	assert.Equal(t, ExtendedProbe{}, status(), "probed in the ended period")
}

func TestExtendedProbeKeepsOnlyTheMergedHostsCurrentAddress(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const retired, kept, port = "192.0.2.103", "192.0.2.104", 8006
	target, source := f.host(retired), f.host(kept)
	banners := NewBannerRepository(f.db)
	requireHeld(t)(banners.RecordExtendedProbe(f.ctx, target, retired, port, f.read(time.Now()), "ssh"))
	requireHeld(t)(banners.RecordExtendedProbe(f.ctx, source, kept, port, f.read(time.Now()), "https"))
	f.exec("UPDATE hosts SET ip_vacated = true, status = 'gone' WHERE id = $1", target)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	status, err := banners.ExtendedProbeStatus(f.ctx, target, kept, port)
	require.NoError(t, err)
	assert.Equal(t, ExtendedProbe{Done: true, Service: "https"}, status)
	status, err = banners.ExtendedProbeStatus(f.ctx, target, retired, port)
	require.NoError(t, err)
	assert.Equal(t, ExtendedProbe{}, status)
}

func TestLegacyExtendedProbeMarkWithoutOriginDoesNotCount(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, port = "192.0.2.105", 3000
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	requireHeld(t)(banners.MarkExtendedProbeDone(f.ctx, id, ip, port, f.read(time.Now())))
	status, err := banners.ExtendedProbeStatus(f.ctx, id, ip, port)
	require.NoError(t, err)
	assert.Equal(t, ExtendedProbe{}, status)
}

func TestSilentExtendedProbeCanReplaceAServiceAfterReopening(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, port = "192.0.2.106", 3000
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	status := func() ExtendedProbe {
		probe, err := banners.ExtendedProbeStatus(f.ctx, id, ip, port)
		require.NoError(t, err)
		return probe
	}
	record := func(service string) {
		requireHeld(t)(banners.RecordExtendedProbe(f.ctx, id, ip, port, f.read(time.Now()), service))
	}

	record("http")
	record("")
	assert.Equal(t, ExtendedProbe{Done: true, Service: "http"}, status())

	f.listener(id, port, "closed", time.Now())
	f.listener(id, port, "open", time.Now())
	assert.Equal(t, ExtendedProbe{Reopened: true, Service: "http"}, status())
	record("")
	assert.Equal(t, ExtendedProbe{Done: true}, status())
}

// A plugin reply of the new period counts next to one of the ended period that has
// the same time or a later one.
func TestReplyBelongsToTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.101"
	id := f.host(ip)
	old := f.reply(id, ip)
	f.storeReply(old, true)
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
	f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
	assert.Empty(t, f.currentReplies(id)[id])
	again := f.reply(id, ip)
	again.ObservedAt = old.ObservedAt
	f.storeReply(again, true)
	assert.Len(t, f.currentReplies(id)[id], 1)
	f.exec(`UPDATE identity_observations SET observed_at = now() WHERE host_id = $1 AND period = 0`, id)
	assert.Len(t, f.currentReplies(id)[id], 1, "a later time does not make the ended period current")
}

// The address that survives a merge keeps its period, whichever record does. An
// address that a merge gives up ends its period like any other.
func TestMergeKeepsTheAddressPeriod(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	hosts := NewHostRepository(f.db)
	for i, tc := range []struct {
		name        string
		intoCurrent bool // the record that holds the address survives
	}{{"into the holder", true}, {"into the former holder", false}} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := []string{"192.0.2.95", "192.0.2.96"}[i]
			// The former holder has evidence of an earlier period of the address.
			former := g.host(ip)
			g.title(former, ip, 81, "Former")
			g.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, former)
			g.exec(`UPDATE port_banners SET origin.observed_at = now() + interval '1 second'
				WHERE host_id = $1`, former)
			holder := g.host(ip)
			g.title(holder, ip, webPort, "Holder")
			g.title(holder, ip, 82, "Closed")
			g.listener(holder, 82, "closed", time.Now())

			target, source := former, holder
			if tc.intoCurrent {
				target, source = holder, former
			}
			_, err := hosts.MergeHosts(g.ctx, target, source)
			require.NoError(t, err)
			at := time.Now().Add(2 * time.Second)
			all, err := hosts.HostEvidence(g.ctx, []uuid.UUID{target}, at)
			require.NoError(t, err)
			assert.Equal(t, []string{"Holder"}, all[target].HTTPTitles)
		})
	}

	t.Run("an address given up", func(t *testing.T) {
		g := *f
		g.t = t
		const kept, left = "192.0.2.97", "192.0.2.98"
		target, source := g.host(kept), g.host(left)
		g.title(source, left, webPort, "Left")
		_, err := hosts.MergeHosts(g.ctx, target, source)
		require.NoError(t, err)
		assert.Empty(t, g.evidence(target).HTTPTitles)
		// Another record appears there and is merged in turn, keeping the address.
		again := g.host(left)
		g.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, target)
		_, err = hosts.MergeHosts(g.ctx, target, again)
		require.NoError(t, err)
		g.exec(`UPDATE port_banners SET origin.observed_at = now() WHERE host_id = $1`, target)
		assert.Empty(t, g.evidence(target).HTTPTitles, "the address began a new period in between")
	})
}
