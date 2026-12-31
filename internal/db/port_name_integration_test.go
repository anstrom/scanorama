//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestStoredPortCorroboratedName(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, port = "192.0.2.42", 62078
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	cache := NewDNSCacheRepository(f.db)
	name := func() {
		require.NoError(t, cache.Replace(f.ctx, &DNSCacheAnswer{
			Direction: "reverse", LookupKey: ip, Values: []string{"Watch"}, StartedAt: time.Now(), TTLSeconds: 60,
			Snapshot: f.read(time.Now()).Snapshot,
		}))
	}
	name()
	assert.Nil(t, f.resolve(id).Identity.Hardware.ProductID)
	f.listener(id, port, PortStateOpen, time.Now())
	require.NoError(t, cache.Replace(f.ctx, &DNSCacheAnswer{
		Direction: "reverse", LookupKey: ip, StartedAt: time.Now(), TTLSeconds: 60, MaxTTLSeconds: 600,
	}))
	a := f.resolve(id).Identity
	assert.Equal(t, "apple-watch", valueOrEmpty(a.Hardware.ProductID))
	assert.Equal(t, "watchOS", valueOrEmpty(a.OS.Label))
	assert.Nil(t, a.OS.Version)
	assert.Equal(t, identity.OSEmbedded, a.OS.Applicability)

	systems, err := f.db.operatingSystems(f.ctx, f.db.evidenceWindow(time.Now()), []uuid.UUID{id})
	require.NoError(t, err)
	assert.Equal(t, "watchOS", valueOrEmpty(systems[id].Label))

	require.NoError(t, hosts.RefreshDeviceType(f.ctx, id))
	assert.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE id=$1 AND device_type='wearable'", id))
	filtered, total, err := hosts.ListHosts(f.ctx, &HostFilters{DeviceType: "wearable"}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, filtered, 1)
	assert.Equal(t, id, filtered[0].ID)
	changed, busy, err := hosts.RefreshDeviceTypes(f.ctx, []uuid.UUID{id}, time.Now)
	require.NoError(t, err)
	assert.Zero(t, changed)
	assert.Empty(t, busy)

	at := time.Now()
	requireHeld(t)(hosts.UpdateDetectedOS(f.ctx, ip, f.read(at), &Host{
		ID: id, OSName: new("Apple iOS 15.0 - 15.6 (Darwin 21.1.0 - 21.6.0)"), OSFamily: new("iOS"),
		OSMethod: new("nmap"), OSConfidence: new(100), OSDetectedAt: &at,
		OSDetails: JSONB(`{"open_and_closed_tcp":true}`),
	}))
	a = f.resolve(id).Identity
	require.NotNil(t, a.OS.NmapGuess)
	assert.Equal(t, "apple-watch", valueOrEmpty(a.Hardware.ProductID))
	assert.Equal(t, "watchOS", valueOrEmpty(a.OS.Label))
	assert.Nil(t, a.OS.Version)

	f.listener(id, port, PortStateClosed, time.Now())
	assert.Nil(t, f.resolve(id).Identity.Hardware.ProductID)
	require.NoError(t, hosts.RefreshDeviceType(f.ctx, id))
	assert.Zero(t, f.count("SELECT count(*) FROM hosts WHERE id=$1 AND device_type='wearable'", id))
	f.exec(`UPDATE hosts SET device_type='workstation', device_type_source='manual' WHERE id=$1`, id)
	require.NoError(t, hosts.RefreshDeviceType(f.ctx, id))
	assert.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE id=$1 AND device_type='workstation'", id))
	f.listener(id, port, PortStateOpen, time.Now())
	require.NotNil(t, f.resolve(id).Identity.Hardware.ProductID)
	f.reclaim(id)
	name()
	require.Len(t, f.evidence(id).ReverseNames, 1)
	assert.Nil(t, f.resolve(id).Identity.Hardware.ProductID)
}
