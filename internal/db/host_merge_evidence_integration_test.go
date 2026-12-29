//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

func TestMergeHosts_EvidenceOfSurvivingAddress(t *testing.T) {
	f := newMergeFixture(t)
	for name, role := range map[string]string{"ordinary": mergeRoleUp, "floating": mergeRoleUp + `, is_vip = true`} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, role+`, mac_address='02:00:00:00:00:a1'`,
				mergeRoleStale+`, mac_address='02:00:00:00:00:b1'`, func(t *testing.T, m mergePair) {
					seen := time.Now().Truncate(time.Microsecond).Add(-2 * time.Hour)
					f.observeWeb(m.a, mergeIPA, seen)
					f.observeWeb(m.b, mergeIPB, seen.Add(time.Hour))
					f.exec(`UPDATE certificates SET issuer =
						CASE WHEN host_id = $1 THEN 'HP Inc' ELSE 'Other' END`, m.a)
					f.exec(`INSERT INTO certificates(host_id,port,sans,origin)
					SELECT host_id,50000,CASE WHEN host_id=$1 THEN ARRAY['talos','talos.default']
						ELSE ARRAY['other.example'] END,origin FROM certificates`, m.a)
					f.listener(m.a, 50000, "open", seen)
					f.exec(`UPDATE port_banners SET script_origin=origin,script_title=service,script_banner='script'`)
					// At two more ports only one of the two sources has a current read.
					f.exec(`INSERT INTO port_banners(host_id,port,protocol,origin,http_title,script_origin,script_title)
					SELECT host_id, p,'tcp',CASE WHEN p=81 THEN origin END, 'grab',
						CASE WHEN p=82 THEN origin END,'script' FROM port_banners, generate_series(81,82) p`)
					before := f.evidence(m.a)
					require.Len(t, before.Reads, 4)
					require.Len(t, before.Certificates, 2)
					snap := func(id uuid.UUID) []string {
						return f.texts(t, `SELECT (to_jsonb(o)-'host_id')::text FROM identity_observations o
						WHERE host_id=$1 AND state='collected' ORDER BY id`, id)
					}
					replies := append(snap(m.a), snap(m.b)...)
					require.NotEmpty(t, replies)
					f.merge(t, m.target, m.source)
					assert.ElementsMatch(t, replies, snap(m.target))
					after := f.evidence(m.target)
					assert.Equal(t, before.Reads, after.Reads)
					assert.Equal(t, before.Certificates, after.Certificates)
					for i := range before.Replies {
						before.Replies[i].HostID = m.target
					}
					assert.Equal(t, before.Replies, after.Replies)
					assert.Equal(t, before.Period, after.Period)
					assert.Equal(t, before.SNMPSysDescr, after.SNMPSysDescr)
					assert.Equal(t, 1, f.count(`SELECT count(*) FROM host_snmp_data WHERE (origin).address=$1
					AND (origin).observed_at=$2 AND (origin).mac='02:00:00:00:00:a1'`, mergeIPA, seen))
					got := f.products(m.target)
					if name == "ordinary" {
						assert.Equal(t, []string{"HP Inc"}, got.CertIssuers)
					} else {
						assert.Empty(t, got.CertIssuers)
					}
					host, err := f.hosts.GetHost(f.ctx, m.target)
					require.NoError(t, err)
					signals := devicetype.HardwareSignals{OpenPorts: host.OpenPortKeys, VIP: host.IsVIP}
					hints := devicetype.PlatformHints(signals, got.PlatformCertificates)
					require.Len(t, hints, 1)
					assert.Equal(t, "Talos Linux", hints[0].Name)
					assert.Equal(t, name == "floating", hints[0].SharedAddress)
				})
		})
	}
}

func TestMergeHosts_PendingConflictKeepsReads(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
		at := time.Now().Truncate(time.Microsecond).Add(-2 * time.Hour)
		f.observeWeb(m.a, mergeIPA, at)
		f.observeWeb(m.b, mergeIPB, at.Add(time.Hour))
		f.exec(`UPDATE port_banners SET script_origin=origin, script_title='script'`)
		before := f.evidence(m.a)
		f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES ($1,'02:00:00:00:00:b2')`, m.a)
		f.merge(t, m.target, m.source)
		require.Equal(t, 1, f.count(`DELETE FROM host_mac_conflicts WHERE host_id=$1 RETURNING 1`, m.target))
		after := f.evidence(m.target)
		assert.Equal(t, before.Certificates, after.Certificates)
		assert.Equal(t, before.Reads, after.Reads)
		assert.Equal(t, before.SNMPSysDescr, after.SNMPSysDescr)
	})
}
