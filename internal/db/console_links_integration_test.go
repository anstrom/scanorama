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
)

func TestConsoleLinks(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const a, b, mac = "192.0.2.1", "198.51.100.2", "02:00:00:00:00:01"
	left, right := f.host(a), f.host(b)
	f.exec(`INSERT INTO networks(name,cidr,discovery_method) VALUES
		('East','192.0.2.0/24','tcp'),('West','198.51.100.0/24','tcp')`)
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, left, mac)
	o := f.reply(left, a)
	o.Source = "ubiquiti.discovery"
	o.Target.Endpoint = netip.MustParseAddrPort("192.0.2.1:10001")
	o.Target.MAC = mac
	o.Facts = []capability.StoredFact{
		{Source: o.Source + ".mac", ParserRef: "ubiquiti.discovery.v1", Value: mac,
			Interfaces: map[netip.Addr]string{netip.MustParseAddr(b): mac}},
		{Source: o.Source + ".model_code", ParserRef: "ubiquiti.discovery.v1", Value: "UDR7"},
	}
	f.storeReply(o, true)
	repo := NewIdentityRepository(f.db)
	check := func(visible bool) {
		t.Helper()
		for _, pair := range []struct {
			id    uuid.UUID
			other LinkedHost
		}{{left, LinkedHost{ID: right, IPAddress: b}}, {right, LinkedHost{ID: left, IPAddress: a}}} {
			got, err := repo.LinkedHosts(f.ctx, pair.id)
			require.NoError(t, err)
			if visible {
				require.Equal(t, []LinkedHost{pair.other}, got)
			} else {
				require.Empty(t, got)
			}
		}
	}
	check(false) // No independently observed MAC.
	f.exec(`UPDATE hosts SET mac_address='02:00:00:00:00:02' WHERE id=$1`, right)
	check(false)
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, right, mac)
	check(false) // The old report predates this address period.
	o.ObservedAt = time.Now().UTC()
	f.storeReply(o, true)
	check(true)
	assert.Empty(t, f.currentReplies(right)[right])
	for _, id := range []uuid.UUID{left, right} {
		f.exec(`UPDATE hosts SET is_vip=true WHERE id=$1`, id)
		check(false)
		f.exec(`UPDATE hosts SET is_vip=false WHERE id=$1`, id)
		f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES ($1,'02:00:00:00:00:03')`, id)
		check(false)
		f.exec(`DELETE FROM host_mac_conflicts WHERE host_id=$1`, id)
		check(true)
	}
	f.exec(`UPDATE hosts SET ip_vacated=true WHERE id=$1`, right)
	check(false)
	f.exec(`UPDATE hosts SET ip_vacated=false WHERE id=$1`, right)
	check(false) // The old report predates this address period.
	o.ObservedAt = time.Now().UTC()
	f.storeReply(o, true)
	check(true)
	f.exec(`DELETE FROM networks WHERE name='West'`)
	check(false)
	f.exec(`INSERT INTO networks(name,cidr,discovery_method) VALUES ('West','198.51.100.0/24','tcp')`)
	check(true)
	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '31 days' WHERE host_id=$1`, left)
	check(false)
	o.ObservedAt = time.Now().UTC()
	f.storeReply(o, true)
	check(true)
	o.ObservedAt = time.Now().UTC()
	o.Facts[0].Interfaces = nil
	f.storeReply(o, true)
	check(false) // The latest whole reply wins, even when it lists no peers.

	// Different interfaces need not share a MAC. The peer must confirm its own.
	const otherMAC = "02:00:00:00:00:04"
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, right, otherMAC)
	o.ObservedAt = time.Now().UTC()
	o.Facts[0].Interfaces = map[netip.Addr]string{netip.MustParseAddr(b): otherMAC}
	f.storeReply(o, true)
	check(true)
	f.exec(`UPDATE hosts SET ip_address='192.0.2.3' WHERE id=$1`, left)
	f.exec(`UPDATE hosts SET ip_address=$2 WHERE id=$1`, left, a)
	check(false) // Returning to an address starts a new period.
}
