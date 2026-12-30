//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestMDNSModelObservation(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.36"
	id := f.host(ip)
	addr := IPAddr{IP: net.ParseIP(ip)}
	hosts := NewHostRepository(f.db)
	inventory := NewIdentityRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	write := func(info MDNSInfo, expected bool) {
		t.Helper()
		info.Snapshot, info.ObservedAt = snapshot, time.Now()
		saved, writeErr := hosts.UpdateMDNSInfo(f.ctx, id, addr, info)
		require.NoError(t, writeErr)
		require.Equal(t, expected, saved)
	}
	read := func() []structured.Reply {
		t.Helper()
		page, readErr := inventory.HostPlatform(f.ctx, []uuid.UUID{id})
		require.NoError(t, readErr)
		return page[id].Structured
	}

	// A name update must never promote the old display cache to new evidence.
	f.exec(`UPDATE hosts SET mdns_model='AppleTV5,3' WHERE id=$1`, id)
	write(MDNSInfo{Name: "screen.local"}, true)
	require.Empty(t, read())
	write(MDNSInfo{Model: "AppleTV6,2"}, true)
	expected := structured.Reply{Source: "mdns.device", Fields: map[string]string{"model": "AppleTV6,2"}}
	require.Equal(t, []structured.Reply{expected}, read())
	current := f.currentReplies(id)[id]
	require.Len(t, current, 1)
	assert.Zero(t, current[0].Target.Endpoint.Port())
	write(MDNSInfo{OSXVersion: "23"}, true)
	require.Equal(t, current, f.currentReplies(id)[id])
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days' WHERE host_id=$1`, id)
	write(MDNSInfo{Name: "renamed.local"}, true)
	require.Empty(t, read())
	const models = `SELECT count(*) FROM identity_observations WHERE host_id=$1 AND source='mdns.device'`
	assert.Equal(t, 1, f.count(models, id))

	write(MDNSInfo{Model: "iPhone15,4"}, true)
	require.Len(t, read(), 1)
	assert.Equal(t, "iPhone15,4", read()[0].Fields["model"])
	write(MDNSInfo{Model: "AppleTV6,2"}, true)
	require.Equal(t, []structured.Reply{expected}, read())
	f.exec(`UPDATE hosts SET ip_address='192.0.2.37' WHERE id=$1`, id)
	f.exec(`UPDATE hosts SET ip_address=$2 WHERE id=$1`, id, ip)
	write(MDNSInfo{Model: "AppleTV6,2"}, false)
	assert.Empty(t, read())
	assert.Equal(t, 3, f.count(models, id))
}

func TestMDNSUnicastPortClosure(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.44"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	info := MDNSInfo{Snapshot: snapshot, ObservedAt: time.Now(),
		ServicePort: 7000, Model: "AppleTV6,2", OSVersion: "18.2"}
	requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, info))
	require.Equal(t, "tvOS 18.2", f.resolve(id).Identity.OS.Shown.Label)
	f.listener(id, 7000, "closed", time.Now())
	require.Nil(t, f.resolve(id).Identity.OS.Shown)
}

func TestMDNSVersionReplayAndClosure(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.45"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	save := func(at time.Time, want bool) {
		t.Helper()
		saved, saveErr := hosts.SaveMDNSServices(f.ctx, ip, snapshot, at,
			[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2", Version: "18.2"}})
		require.NoError(t, saveErr)
		require.Equal(t, want, saved)
	}
	// Resolve on day 31. Only the second browse is still current, even
	// though it reported the same release as the first one.
	const day = 24 * time.Hour
	start := time.Now().Add(-31 * day).Truncate(time.Microsecond)
	f.exec("UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2::inet", start.Add(-day), ip)
	save(start, true)
	save(start.Add(29*day), true)
	save(start.Add(29*day), false)
	const count = "SELECT count(*) FROM identity_observations WHERE host_id=$1 AND source='mdns.service'"
	require.Equal(t, 2, f.count(count, id))
	resolved := f.resolve(id).Identity
	require.Equal(t, new("apple-tv-4k-1"), resolved.Hardware.ProductID)
	require.NotNil(t, resolved.OS.Shown)
	require.Equal(t, "tvOS 18.2", resolved.OS.Shown.Label)
	f.listener(id, 7000, "closed", time.Now())
	resolved = f.resolve(id).Identity
	require.Nil(t, resolved.OS.Shown)
	require.Nil(t, resolved.Hardware.ProductID)
	save(time.Now(), true)
	require.Equal(t, "tvOS 18.2", f.resolve(id).Identity.OS.Shown.Label)
}

func TestMDNSServiceImport(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.46"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	services := make([]MDNSService, 2, 3)
	services[0] = MDNSService{Type: "_ipp._tcp", Port: 631, Model: "Printer A"}
	services[1] = MDNSService{Type: "_ipps._tcp", Port: 631, Model: "Printer A"}
	at := time.Now().Add(-time.Minute)
	save := func(addr string, want bool) {
		t.Helper()
		saved, saveErr := hosts.SaveMDNSServices(f.ctx, addr, snapshot, at, services)
		require.NoError(t, saveErr)
		require.Equal(t, want, saved)
	}
	save("192.0.2.47", false)
	save(ip, true)
	// Simulate a lost classification update after the observation committed.
	f.exec(`UPDATE hosts SET device_type='unknown' WHERE id=$1`, id)
	save(ip, false)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM hosts WHERE id=$1 AND status='up'
 AND device_type='printer' AND mdns_model IS NULL`, id))
	sig, _, err := hosts.LoadDeviceTypeSignals(f.ctx, id)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"_ipp._tcp", "_ipps._tcp"}, sig.MDNSServices)
	require.Len(t, sig.Structured, 2)
	services = append(services, MDNSService{Type: "_ipp._tcp", Port: 631, Model: "Printer B"})
	at = time.Now()
	save(ip, true)
	require.Len(t, f.currentReplies(id)[id], 3)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM identity_observations
 WHERE host_id=$1 AND source='mdns.device'`, id))
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days' WHERE host_id=$1`, id)
	sig, _, err = hosts.LoadDeviceTypeSignals(f.ctx, id)
	require.NoError(t, err)
	require.Empty(t, sig.MDNSServices)
	f.exec(`INSERT INTO host_mac_conflicts (host_id,reported_mac) VALUES ($1,'02:00:00:00:00:01')`, id)
	save(ip, false)
	f.exec(`DELETE FROM host_mac_conflicts WHERE host_id=$1`, id)
	f.exec(`UPDATE hosts SET ip_address='192.0.2.48' WHERE id=$1`, id)
	f.exec(`UPDATE hosts SET ip_address=$2 WHERE id=$1`, id, ip)
	save(ip, false)
}

func TestMDNSCurrentHardware(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.49"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	save := func(service string, model string) {
		t.Helper()
		saved, err := hosts.SaveMDNSServices(f.ctx, ip, snapshot, time.Now(),
			[]MDNSService{{Type: service, Port: 7000, Model: model}})
		require.NoError(t, err)
		require.True(t, saved)
	}
	check := func(want string) {
		t.Helper()
		sig, _, err := hosts.LoadDeviceTypeSignals(f.ctx, id)
		require.NoError(t, err)
		require.Equal(t, want, sig.MDNSModel)
	}
	save("_airplay._tcp", "AppleTV6,2")
	check("AppleTV6,2")
	save("_raop._tcp", "AppleTV18,1")
	check("")
	save("_airplay._tcp", "AppleTV18,1")
	check("AppleTV18,1")
	f.exec(`UPDATE hosts SET mdns_model='AppleTV6,2' WHERE id=$1`, id)
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days' WHERE host_id=$1`, id)
	check("")
}

func (f *retentionFixture) signals(id uuid.UUID) devicetype.Signals {
	f.t.Helper()
	sig, _, err := NewHostRepository(f.db).LoadDeviceTypeSignals(f.ctx, id)
	require.NoError(f.t, err)
	return sig
}

func (f *retentionFixture) products(id uuid.UUID) HostPlatform {
	f.t.Helper()
	page, err := NewIdentityRepository(f.db).HostPlatform(f.ctx, []uuid.UUID{id})
	require.NoError(f.t, err)
	return page[id]
}

const macBookCode = "MacBookPro18,3"

func TestSharedPrinterKeepsHostModel(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.13"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	save := func(services ...MDNSService) {
		t.Helper()
		saved, saveErr := hosts.SaveMDNSServices(f.ctx, ip, snapshot, time.Now(), services)
		require.NoError(t, saveErr)
		require.True(t, saved)
	}
	printer := MDNSService{Type: "_ipp._tcp", Port: 631, Model: "HP LaserJet"}
	save(MDNSService{Type: "_airplay._tcp", Port: 7000, Model: macBookCode}, printer)
	sig := f.signals(id)
	assert.Equal(t, macBookCode, sig.MDNSModel)
	assert.Equal(t, devicetype.Laptop, devicetype.Classify(sig).Type)
	assert.ElementsMatch(t, []string{"_airplay._tcp", "_ipp._tcp"}, sig.MDNSServices)
	assert.Equal(t, macBookCode, CurrentMDNSModel(f.products(id).Structured))

	save(MDNSService{Type: "_raop._tcp", Port: 7001, Model: "AppleTV6,2"})
	sig = f.signals(id)
	assert.Empty(t, sig.MDNSModel, "two hardware signals disagree")
	assert.ElementsMatch(t, []string{"_airplay._tcp", "_ipp._tcp", "_raop._tcp"}, sig.MDNSServices)
}

func TestUnicastMDNSEvidence(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.20"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	now := time.Now()
	update := func(info MDNSInfo) {
		t.Helper()
		snapshot, err := hosts.MDNSSnapshot(f.ctx)
		require.NoError(t, err)
		info.Snapshot = snapshot
		requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, info))
	}
	replies := func() int {
		return f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1 AND state = 'collected'`, id)
	}

	update(MDNSInfo{Model: macBookCode})
	assert.Zero(t, replies(), "read at an unknown time")

	read := now.Add(-time.Hour).UTC().Truncate(time.Microsecond)
	update(MDNSInfo{Model: macBookCode, ObservedAt: read})
	assert.Equal(t, macBookCode, f.signals(id).MDNSModel)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_observations
		WHERE host_id = $1 AND state = 'collected' AND observed_at = $2`, id, read), "the time of the read")

	update(MDNSInfo{Conflict: []string{macBookCode, "AppleTV6,2"}, ObservedAt: now.Add(-time.Minute)})
	assert.Empty(t, f.signals(id).MDNSModel)
	assert.Equal(t, 3, replies(), "both claims stay available for inspection")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM hosts WHERE id = $1 AND mdns_model IS NULL`, id))

	// An imported service does not settle it.
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	requireHeld(t)(hosts.SaveMDNSServices(f.ctx, ip, snapshot, now.Add(-time.Second),
		[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: macBookCode}}))
	assert.Empty(t, f.signals(id).MDNSModel)

	update(MDNSInfo{Model: macBookCode, ObservedAt: now})
	assert.Equal(t, macBookCode, f.signals(id).MDNSModel, "a later lookup without a conflict")
}

func TestMDNSUnrecognizedTypes(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.58"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	save := func(at time.Time, services ...MDNSService) bool {
		t.Helper()
		ok, err := hosts.SaveMDNSServices(f.ctx, ip, snapshot, at, services)
		require.NoError(t, err)
		return ok
	}
	read := func() HostPlatform {
		t.Helper()
		page, err := NewIdentityRepository(f.db).HostPlatform(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		return page[id]
	}
	first := time.Now().Add(-time.Minute)
	require.True(t, save(first, MDNSService{Type: "_sample._tcp"}))
	require.Equal(t, []string{"_sample._tcp"}, read().UnrecognizedMDNSTypes)
	require.Empty(t, f.currentReplies(id)[id])
	require.Empty(t, f.signals(id).MDNSServices)
	require.True(t, save(time.Now(), MDNSService{Type: "_second._udp"}, MDNSService{Type: "_third._tcp"},
		MDNSService{Type: "_ipp._tcp", Port: 631}))
	require.False(t, save(first, MDNSService{Type: "_late._udp"}))
	require.Equal(t, []string{"_second._udp", "_third._tcp"}, read().UnrecognizedMDNSTypes)
	require.Equal(t, 1, f.count(
		"SELECT count(*) FROM identity_observations WHERE host_id=$1 AND source='mdns.types'", id))
	require.Equal(t, []string{"_ipp._tcp"}, f.signals(id).MDNSServices)
	f.exec("UPDATE identity_observations SET observed_at=now()-interval '31 days' WHERE host_id=$1", id)
	require.Empty(t, read().UnrecognizedMDNSTypes)
	require.True(t, save(time.Now(), MDNSService{Type: "_sample._tcp"}))
	f.exec("UPDATE hosts SET ip_address='192.0.2.59' WHERE id=$1", id)
	f.exec("UPDATE hosts SET ip_address=$2 WHERE id=$1", id, ip)
	require.Empty(t, read().UnrecognizedMDNSTypes)
	require.False(t, save(time.Now(), MDNSService{Type: "_moved._tcp"}))
}

func TestMDNSListingDoesNotRenewAdapter(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.57"
	id := f.host(ip)
	f.exec("UPDATE hosts SET mac_address='02:00:00:00:00:57' WHERE id=$1", id)
	hosts := NewHostRepository(f.db)
	seen := func() time.Time {
		t.Helper()
		rows, err := hosts.DeviceTypeSignals(f.ctx, []uuid.UUID{id}, time.Now())
		require.NoError(t, err)
		return rows[id].Adapter.ObservedAt
	}
	list := func(service string) {
		t.Helper()
		snapshot, err := hosts.MDNSSnapshot(f.ctx)
		require.NoError(t, err)
		saved, err := hosts.SaveMDNSServices(f.ctx, ip, snapshot, time.Now(), []MDNSService{{Type: service}})
		require.NoError(t, err)
		require.True(t, saved)
		require.Equal(t, []string{service}, f.products(id).UnrecognizedMDNSTypes)
	}
	list("_example._udp")
	require.Zero(t, f.count("SELECT count(*) FROM adapter_sightings WHERE host_id=$1", id))
	require.True(t, seen().IsZero())

	f.exec("SELECT record_adapter_sighting($1,'02:00:00:00:00:57','Example',now(),NULL)", ip)
	before := seen()
	require.False(t, before.IsZero())
	list("_another._udp")
	require.Equal(t, before, seen())
}
