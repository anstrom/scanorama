//go:build integration

package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (f *mergeFixture) groups(t *testing.T) deviceGroups {
	t.Helper()
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	groups, err := readDeviceGroups(f.ctx, v.tx, f.db.evidenceWindow(v.at))
	require.NoError(t, err)
	return groups
}

func TestDeviceMembership(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1")
	ids := []uuid.UUID{a, b, c}
	f.exec(`UPDATE hosts SET tags='{lab}',notes='keep',ignore_scanning=true WHERE id=$1`, a)
	f.port(f.job("completed", 1, "sample"), b, 443, "open", "1")
	snapshot := func() []string {
		return f.texts(t, `SELECT row_to_json(r)::text FROM (
 SELECT to_jsonb(h) AS data FROM hosts h UNION ALL SELECT to_jsonb(p) FROM port_scans p
 UNION ALL SELECT to_jsonb(j) FROM scan_jobs j UNION ALL SELECT to_jsonb(a) FROM address_periods a
 UNION ALL SELECT to_jsonb(o) FROM identity_observations o UNION ALL SELECT to_jsonb(i) FROM host_ip_history i
 UNION ALL SELECT to_jsonb(e) FROM host_status_events e UNION ALL SELECT to_jsonb(d) FROM identity_decisions d
 ) r ORDER BY 1`)
	}
	before := snapshot()
	require.NoError(t, f.hosts.JoinHosts(f.ctx, ids))
	require.ElementsMatch(t, ids, f.groups(t)[a])
	require.Equal(t, before, snapshot())
	require.NoError(t, f.hosts.SeparateHost(f.ctx, a, false))
	require.ElementsMatch(t, ids[1:], f.groups(t)[c])
	require.NoError(t, f.hosts.SeparateHost(f.ctx, b, true))
	require.Empty(t, f.groups(t))
	require.Equal(t, before, snapshot())
	require.NoError(t, f.hosts.JoinHosts(f.ctx, ids))
	f.exec("UPDATE hosts SET status='gone' WHERE id=$1", b)
	require.ElementsMatch(t, ids, f.groups(t)[b])
	f.exec("UPDATE hosts SET mac_address='02:00:00:00:00:01' WHERE id=$1", a)
	f.exec("UPDATE hosts SET mac_address='02:00:00:00:00:02' WHERE id=$1", a)
	require.ElementsMatch(t, ids, f.groups(t)[a])
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", a)
	replacement := f.host("192.0.2.1")
	require.Empty(t, f.groups(t)[replacement])
	f.exec("UPDATE hosts SET ip_address='192.0.2.9',ip_vacated=false WHERE id=$1", a)
	require.ElementsMatch(t, ids, f.groups(t)[a])
	require.NoError(t, f.hosts.SeparateHost(f.ctx, a, false))
	f.exec("UPDATE hosts SET is_vip=true WHERE id=$1", c)
	require.Empty(t, f.groups(t))
	require.Error(t, f.hosts.JoinHosts(f.ctx, ids))
	f.exec("UPDATE hosts SET is_vip=false,kubernetes_role='service_address' WHERE id=$1", c)
	require.Error(t, f.hosts.JoinHosts(f.ctx, ids))
	require.Error(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, a}))
	require.Error(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, uuid.New()}))
}

func TestConcurrentDeviceJoins(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1")
	done := make(chan error, 2)
	for _, id := range []uuid.UUID{a, c} {
		go func() { done <- f.hosts.JoinHosts(f.ctx, []uuid.UUID{id, b}) }()
	}
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.ElementsMatch(t, []uuid.UUID{a, b, c}, f.groups(t)[b])
}

func TestAutomaticDeviceMembership(t *testing.T) {
	f := newMergeFixture(t)
	const a, b, mac = "192.0.2.1", "198.51.100.1", "02:00:00:00:00:01"
	left, right := f.host(a), f.host(b)
	third := f.host("198.51.100.2")
	f.exec(`INSERT INTO networks(name,cidr,discovery_method) VALUES
 ('East','192.0.2.0/24','tcp'),('West','198.51.100.0/24','tcp')`)
	f.exec("UPDATE hosts SET mac_address=$1", mac)
	o := f.reply(left, a)
	o.Source = "ubiquiti.discovery"
	o.Target.MAC = mac
	o.Target.Endpoint = netip.MustParseAddrPort("192.0.2.1:10001")
	report := func(value string) {
		o.ObservedAt = time.Now().UTC()
		o.Facts = []capability.StoredFact{{Source: o.Source + ".mac", ParserRef: "ubiquiti.discovery.v1", Value: mac,
			Interfaces: map[netip.Addr]string{netip.MustParseAddr(b): value,
				netip.MustParseAddr("198.51.100.2"): value}}}
		f.storeReply(o, true)
	}
	report(mac)
	require.Len(t, f.groups(t)[left], 3)
	extra := f.host("192.0.2.8")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{left, extra}))
	require.Equal(t, 2, f.count("SELECT count(*) FROM device_members"))
	require.NoError(t, f.hosts.SeparateHost(f.ctx, extra, false))
	require.NoError(t, f.hosts.SeparateHost(f.ctx, left, false))
	require.ElementsMatch(t, []uuid.UUID{right, third}, f.groups(t)[third])
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", left)
	f.exec("UPDATE hosts SET ip_vacated=false WHERE id=$1", left)
	o = f.reply(left, a)
	o.Source = "ubiquiti.discovery"
	o.Target.MAC = mac
	o.Target.Endpoint = netip.MustParseAddrPort("192.0.2.1:10001")
	report(mac)
	require.Empty(t, f.groups(t)[left])
	report("02:00:00:00:00:02")
	require.Empty(t, f.groups(t))
	report(mac)
	require.NoError(t, f.hosts.SeparateHost(f.ctx, right, false))
	report(mac)
	require.Empty(t, f.groups(t))
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{left, right}))
	require.Len(t, f.groups(t)[left], 3)
	report("02:00:00:00:00:02")
	require.Len(t, f.groups(t)[left], 2)
}

func TestDeviceMergeChoices(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c, d := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3"), f.host("192.0.2.4")
	f.set(a, "status='gone',last_seen=now()-interval '1 day'")
	f.set(b, "status='up',last_seen=now(),custom_name='Second',device_type='router',device_type_source='manual'")
	dates := f.row(t, b, "name_decided_at", "type_decided_at")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, c}))
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{b, d}))
	f.merge(t, a, b)
	require.Equal(t, dates, f.row(t, a, "name_decided_at", "type_decided_at"))
	require.ElementsMatch(t, []uuid.UUID{a, c, d}, f.groups(t)[a])
	require.NoError(t, f.hosts.SeparateHost(f.ctx, c, false))
	f.merge(t, a, c)
	require.ElementsMatch(t, []uuid.UUID{a, d}, f.groups(t)[a])
	e, g := f.host("192.0.2.5"), f.host("192.0.2.6")
	f.merge(t, e, d)
	require.ElementsMatch(t, []uuid.UUID{a, e}, f.groups(t)[a])
	require.NoError(t, f.hosts.SeparateHost(f.ctx, a, false))
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{e, g}))
	f.merge(t, a, e)
	require.Empty(t, f.groups(t)[a])
	require.Equal(t, 1, f.count("SELECT count(*) FROM device_members WHERE host_id=$1 AND device_id IS NULL", a))
}

func TestDeviceConcurrentEdits(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c, d := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3"), f.host("192.0.2.4")
	tx, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(f.ctx, "UPDATE hosts SET last_seen=now() WHERE id=$1", a)
	require.NoError(t, err)
	done := make(chan error, 3)
	go func() { done <- f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b}) }()
	go func() { _, err := f.hosts.MergeHosts(f.ctx, a, c); done <- err }()
	go func() { done <- f.hosts.DeleteHost(f.ctx, d) }()
	require.NoError(t, tx.Commit())
	for range 3 {
		require.NoError(t, <-done)
	}
	require.Len(t, f.groups(t)[a], 2)
}
