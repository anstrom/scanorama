//go:build integration

package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/media"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	pluginTestPort    = 41234
	countCollectedSQL = `SELECT count(*) FROM identity_observations WHERE host_id=$1 AND state='collected'`
)

func (f *retentionFixture) reply(id uuid.UUID, ip string) probe.Observation {
	f.t.Helper()
	snapshot, err := NewHostRepository(f.db).ScanSnapshot(f.ctx)
	require.NoError(f.t, err)
	output, ok := capability.Lookup("http.title")
	require.True(f.t, ok)
	return probe.Observation{
		HostID: id, Source: "test.echo", Snapshot: snapshot,
		Target: probe.Target{Protocol: "udp", Endpoint: netip.AddrPortFrom(netip.MustParseAddr(ip), pluginTestPort),
			State: probe.OpenOrFiltered},
		ObservedAt: time.Now().UTC().Truncate(time.Microsecond),
		Facts:      []capability.StoredFact{{Source: "http.title", ParserRef: output.ParserRef, Value: "Lab"}},
	}
}

func (f *retentionFixture) storeReply(o probe.Observation, wantChanged bool) {
	f.t.Helper()
	changed, err := NewIdentityRepository(f.db).WriteObservation(f.ctx, o)
	require.NoError(f.t, err)
	require.Equal(f.t, wantChanged, changed)
}

func (f *retentionFixture) currentReplies(ids ...uuid.UUID) map[uuid.UUID][]probe.Observation {
	f.t.Helper()
	current, err := NewIdentityRepository(f.db).CurrentPluginObservations(f.ctx, ids)
	require.NoError(f.t, err)
	return current
}

func TestPluginObservationClosure(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.30"
	id := f.host(ip)
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,service_product)
		SELECT id,$2,$3,'udp','open',started_at,'Synthetic service' FROM scan_jobs WHERE id=$1`,
		f.job("completed", 4, ""), id, pluginTestPort)
	f.originOfPorts()
	first := f.reply(id, ip)
	first.ObservedAt = first.ObservedAt.Add(-3 * time.Hour)
	f.storeReply(first, true)
	port := func(protocol, state string, age int) {
		f.exec(`INSERT INTO port_scans(job_id, host_id, port, protocol, state, scanned_at)
			SELECT id, $2, $3, $4, $5, started_at FROM scan_jobs WHERE id=$1`,
			f.job("completed", age, ""), id, pluginTestPort, protocol, state)
		f.originOfPorts()
	}
	port("tcp", "closed", 2)
	port("udp", "filtered", 2)
	require.Len(t, f.currentReplies(id)[id], 1)
	port("udp", "closed", 1)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_observations WHERE host_id=$1
		AND state='closed' AND transport='udp'`, id), "plugin evidence must not mask service closure history")
	require.Empty(t, f.currentReplies(id)[id])
	// Unrelated updates and delayed replies must not reopen a closed listener.
	port("udp", "filtered", 0)
	title := "Unrelated NSE title"
	saved, err := NewBannerRepository(f.db).UpsertNSEPortData(f.ctx, ip, &PortBanner{
		HostID: id, Port: pluginTestPort, Protocol: "udp", HTTPTitle: &title,
	})
	require.NoError(t, err)
	require.True(t, saved)
	require.Empty(t, f.currentReplies(id)[id])
	late := f.reply(id, ip)
	late.ObservedAt = late.ObservedAt.Add(-2 * time.Hour)
	_, err = NewIdentityRepository(f.db).WriteObservation(f.ctx, late)
	require.NoError(t, err)
	require.Empty(t, f.currentReplies(id)[id])
	next := f.reply(id, ip)
	next.Facts[0].Value = "New device response"
	f.storeReply(next, true)
	current := f.currentReplies(id)[id]
	require.Len(t, current, 1)
	assert.Equal(t, next.Facts, current[0].Facts)
	assert.True(t, next.ObservedAt.Equal(current[0].ObservedAt))
}

func TestPluginHostRescanSupersedesNetworkReply(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.31"
	id := f.host(ip)
	old := f.reply(id, ip)
	old.NetworkID = uuid.New()
	old.ObservedAt = old.ObservedAt.Add(-time.Hour)
	f.storeReply(old, true)
	next := f.reply(id, ip)
	next.Facts[0].Value = "Updated"
	f.storeReply(next, true)
	current := f.currentReplies(id)[id]
	require.Len(t, current, 1)
	assert.Equal(t, uuid.Nil, current[0].NetworkID)
	assert.Equal(t, next.Facts, current[0].Facts)
	assert.Equal(t, 2, f.count(countCollectedSQL, id))
}

func TestPluginObservationScopeAndAge(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.31"
	id := f.host(ip)
	second := f.host("192.0.2.32")
	network := uuid.New()
	f.exec(`INSERT INTO networks(id,name,cidr,discovery_method) VALUES ($1,'lab','192.0.2.0/24','tcp')`, network)
	o := f.reply(id, ip)
	o.NetworkID = network
	o.ObservedAt = o.ObservedAt.Add(-24 * time.Hour)
	repo := NewIdentityRepository(f.db)
	d := softwareChoice(ip, "", 443)
	d.Target.ProductID, d.Release.Version = "gitlab", "17.8.2"
	choice := f.choose(id, d)
	before := f.resolve(id).Identity.Software
	require.Len(t, before, 1)
	f.storeReply(o, true)
	f.storeReply(f.reply(second, "192.0.2.32"), true)
	after := f.resolve(id).Identity.Software
	assert.Equal(t, before, after)
	assert.Equal(t, []string{choice.ID}, after[0].DecisionIDs)
	all := f.currentReplies(id, second)
	require.Len(t, all[second], 1)
	require.Len(t, all[id], 1)
	got := all[id][0]
	assert.Equal(t, id, got.HostID)
	assert.Equal(t, network, got.NetworkID)
	assert.Equal(t, o.Target.Endpoint, got.Target.Endpoint)
	assert.Equal(t, o.Source, got.Source)
	assert.Equal(t, o.Facts, got.Facts)
	assert.True(t, o.ObservedAt.Equal(got.ObservedAt))
	assert.Empty(t, f.currentReplies(second)[id])
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days'
		WHERE host_id=$1 AND state='collected'`, id)
	_, err := repo.Host(f.ctx, id, nil)
	require.NoError(t, err)
	assert.Empty(t, f.currentReplies(id)[id])
	assert.Equal(t, 1, f.count(countCollectedSQL, id))
}

func TestPluginObservationOwnership(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.33"
	id := f.host(ip)
	f.storeReply(f.reply(id, ip), true)
	inFlight := f.reply(id, ip)
	f.exec(`UPDATE hosts SET ip_address='192.0.2.34' WHERE id=$1`, id)
	require.Empty(t, f.currentReplies(id)[id])
	f.exec(`UPDATE hosts SET ip_address=$2 WHERE id=$1`, id, ip)
	// The reply arrives after the move back. Its timestamp alone would pass.
	inFlight.ObservedAt = time.Now().UTC().Truncate(time.Microsecond)
	f.storeReply(inFlight, false)
	require.Empty(t, f.currentReplies(id)[id])
	require.Equal(t, 1, f.count(countCollectedSQL, id))
	f.storeReply(f.reply(id, ip), true)
	require.Len(t, f.currentReplies(id)[id], 1)
	f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES ($1,'02:00:00:00:00:11')`, id)
	f.storeReply(f.reply(id, ip), false)
	require.Empty(t, f.currentReplies(id)[id])
	f.exec(`UPDATE hosts SET is_vip=true WHERE id=$1`, id)
	f.storeReply(f.reply(id, ip), true)
	require.Len(t, f.currentReplies(id)[id], 1)
}

func TestPluginObservationMerge(t *testing.T) {
	for _, adopt := range []bool{false, true} {
		f := newMigratedRetentionFixture(t)
		const ip = "192.0.2.35"
		target, source := f.host("192.0.2.36"), f.host(ip)
		f.storeReply(f.reply(source, ip), true)
		if adopt {
			f.exec(`UPDATE hosts SET ip_vacated=true WHERE id=$1`, target)
		}
		_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
		require.NoError(t, err)
		require.Equal(t, 1, f.count(countCollectedSQL, target))
		got := f.currentReplies(target, source)
		require.Empty(t, got[source])
		if adopt {
			require.Len(t, got[target], 1)
			assert.Equal(t, target, got[target][0].HostID)
		} else {
			assert.Empty(t, got[target])
		}
	}
}

func TestPluginObservationHostAndEndpointIsolation(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.48"
	id := f.host(ip)
	o := f.reply(id, ip)
	f.storeReply(o, true)
	f.storeReply(o, false)
	host := f.reply(id, ip)
	host.Target.Endpoint = netip.AddrPortFrom(host.Target.Endpoint.Addr(), 0)
	host.Target.State = probe.Ineligible
	host.Target.Protocol = ""
	f.storeReply(host, true)
	require.Len(t, f.currentReplies(id)[id], 2)
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at)
		VALUES ($1,$2,$3,'udp','closed',clock_timestamp())`, f.job("completed", 0, ""), id, pluginTestPort)
	f.originOfPorts()
	current := f.currentReplies(id)[id]
	require.Len(t, current, 1)
	assert.Zero(t, current[0].Target.Endpoint.Port())
	assert.Empty(t, current[0].Snapshot)
	require.Equal(t, 2, f.count(countCollectedSQL, id))
}

func TestPluginObservationRejectsUnreviewedFacts(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.49"
	id := f.host(ip)
	o := f.reply(id, ip)
	repo := NewIdentityRepository(f.db)
	o.Facts = append(o.Facts, capability.StoredFact{Source: "http.title", ParserRef: "wrong", Value: "unsafe"})
	changed, err := repo.WriteObservation(f.ctx, o)
	require.ErrorIs(t, err, ErrInvalidIdentity)
	assert.False(t, changed)
	assert.Zero(t, f.count(countCollectedSQL, id))
}

func TestPluginStructuredEvidenceSharedByPageAndClassifier(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.20"
	id, other := f.host(ip), f.host("192.0.2.21")
	reply := f.reply(id, ip)
	reply.Source = "lab.device"
	reply.Facts = []capability.StoredFact{{Source: "lab.device.platform", ParserRef: "lab.decode.v1", Value: "Bridge"}}
	f.storeReply(reply, true)
	second := f.reply(id, ip)
	second.Source = reply.Source
	second.Target.Endpoint = netip.AddrPortFrom(reply.Target.Endpoint.Addr(), pluginTestPort+1)
	second.Facts = []capability.StoredFact{{Source: "lab.device.board", ParserRef: "lab.decode.v1", Value: "Board-2"}}
	f.storeReply(second, true)
	database := f.db
	read := func(want int) {
		t.Helper()
		page, err := NewIdentityRepository(database).HostPlatform(f.ctx, []uuid.UUID{id, other})
		require.NoError(t, err)
		assert.Empty(t, page[other].Structured)
		sig, _, err := NewHostRepository(database).LoadDeviceTypeSignals(f.ctx, id)
		require.NoError(t, err)
		require.Len(t, sig.Structured, want)
		assert.Equal(t, sig.Structured, page[id].Structured)
		for _, r := range sig.Structured {
			assert.Equal(t, reply.Source, r.Source)
			assert.Len(t, r.Fields, 1, "partial replies from different endpoints must remain separate")
		}
	}
	read(2)
	require.NoError(t, NewHostRepository(f.db).RefreshDeviceType(f.ctx, id))
	read(2)
	current := f.currentReplies(id)[id]
	require.Len(t, current, 2)
	assert.True(t, reply.ObservedAt.Equal(current[0].ObservedAt))
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days'
  WHERE host_id=$1 AND state='collected'`, id)
	read(0)
	database = f.db.WithObservationMaxAge(60 * 24 * time.Hour)
	read(2)
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '10 days'
  WHERE host_id=$1 AND state='collected'`, id)
	database = f.db.WithObservationMaxAge(7 * 24 * time.Hour)
	read(0)
	database = f.db
	read(2)
	assert.Equal(t, 2, f.count(countCollectedSQL, id))
}

func TestUniFiRefreshHistory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.39"
	id := f.host(ip)
	p := ubiquiti.Plugin()
	f.choose(id, identity.OperatorDecision{Action: identity.ActionUnknown, Kind: productcatalog.Hardware,
		Scope: identity.HostScope(), Reason: "No matching model"})
	f.exec("UPDATE hosts SET device_type='router',device_type_confidence=95 WHERE id=$1", id)
	trigger := func() bool {
		known, err := NewSmartScanRepository(f.db).Knowledge(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		h := &Host{Status: HostStatusUp, DeviceType: new("router"), DeviceTypeConfidence: new(95)}
		next := DecideScan(ScanRequest{Stage: StageIdentify, Now: time.Now()}, h, known[id], nil, false)
		facts, err := NewHostRepository(f.db).ProbeEvidence(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		e := facts[id]
		require.True(t, e.ModelAnswered)
		e.State = probe.OpenOrFiltered
		assert.Equal(t, p.Trigger(e), next.Variant == p.ID)
		return p.Trigger(e)
	}
	assert.False(t, trigger(), "unknown decision without prior participation")
	o := f.reply(id, ip)
	o.Source = p.ID
	o.Target.Endpoint = netip.AddrPortFrom(o.Target.Endpoint.Addr(), p.UDPPort)
	o.Facts = []capability.StoredFact{{Source: p.ID + ".platform", ParserRef: "ubiquiti.discovery.v1",
		Value: "Example"}}
	f.storeReply(o, true)
	assert.False(t, trigger(), "fresh reply")
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '40 days' WHERE host_id=$1`, id)
	assert.Empty(t, f.currentReplies(id)[id])
	assert.True(t, trigger(), "refresh beyond identity window")
	f.exec(`UPDATE hosts SET ip_address='192.0.2.40' WHERE id=$1`, id)
	f.exec(`UPDATE hosts SET ip_address=$2 WHERE id=$1`, id, ip)
	assert.False(t, trigger(), "previous address period")
}

func TestAirPlayProbeUsesCurrentScanProduct(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.70"
	id := f.host(ip)
	port := func(service, product, state string, age int) {
		f.t.Helper()
		f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,service_name,service_product)
			SELECT id,$2,7000,'tcp',$3,started_at,$4,$5 FROM scan_jobs WHERE id=$1`,
			f.job("completed", age, ""), id, state, service, product)
		f.originOfPorts()
	}
	matches := func() bool {
		f.t.Helper()
		facts, err := NewHostRepository(f.db).ProbeEvidence(f.ctx, []uuid.UUID{id})
		require.NoError(f.t, err)
		p := media.AirPlay()
		return p.Matches(facts[id])
	}
	port("afs3-fileserver", "", "open", 4)
	assert.False(t, matches())
	port("rtsp", "Apple AirTunes rtspd", "open", 3)
	assert.True(t, matches())
	port("afs3-fileserver", "", "open", 2)
	assert.True(t, matches(), "the port confirmation before the GET does not repeat service detection")
	port("", "", "closed", 1)
	port("afs3-fileserver", "", "open", 0)
	assert.False(t, matches(), "a closure ends the old service evidence")
	grab := webGrab(id, f.read(time.Now()), "Example service", "AirTunes/1.2")
	grab.Port = 7000
	requireHeld(t)(NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, grab))
	assert.True(t, matches(), "the stored HTTP Server header identifies AirPlay without mDNS")
}
