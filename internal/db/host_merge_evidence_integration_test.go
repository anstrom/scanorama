//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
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

// A more recent result from the other address must not mask a service,
// whether either, both or neither scan has already expired.
func TestMergeHosts_PortProducts(t *testing.T) {
	f := newMergeFixture(t)
	for _, purged := range []string{"neither", "both", "current", "other", "same job"} {
		t.Run(purged, func(t *testing.T) {
			f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
				at := time.Now().Truncate(time.Microsecond).Add(-2 * time.Hour)
				require.True(t, f.store(m.a, mergeIPA, f.read(at), product(443, "GitLab")))
				other := product(443, "nginx")
				other.ServiceName = new("https")
				require.True(t, f.store(m.b, mergeIPB, f.read(at.Add(time.Hour)), other, product(80, "nginx")))
				if purged == "same job" {
					f.exec(`UPDATE port_scans SET job_id=(SELECT job_id FROM port_scans WHERE host_id=$1)
						WHERE host_id=$2`, m.a, m.b)
				}
				limits := RetentionLimits{MaxAgeDays: 1}
				for name, id := range map[string]uuid.UUID{"current": m.a, "other": m.b} {
					if purged == name || purged == "both" {
						n, _, err := f.repo.PurgeHost(f.ctx, id, limits)
						require.NoError(t, err)
						require.Equal(t, 1, n)
					}
				}
				f.merge(t, m.target, m.source)
				check := func() {
					t.Helper()
					host, err := f.hosts.GetHost(f.ctx, m.target)
					require.NoError(t, err)
					require.Len(t, host.Ports, 2)
					assert.Empty(t, host.Ports[0].Service)
					assert.Equal(t, "http", host.Ports[1].Service)
					assert.Equal(t, []string{"443/tcp http GitLab", "80/tcp unknown "}, f.services())
					assert.Equal(t, 1, f.count(`SELECT count(*) FROM port_observations
						WHERE host_id=$1 AND port=443 AND (origin).address=$2 AND (origin).observed_at=$3
						  AND (origin).period=address_period($2)`, m.target, mergeIPA, at))
					assert.Equal(t, 3, f.count(`SELECT count(*) FROM identity_observations
						WHERE host_id=$1 AND source='port-scan'`, m.target))
					products := f.resolve(m.target).Identity.Software
					require.Len(t, products, 1)
					assert.Equal(t, "gitlab", *products[0].ProductID)
				}
				check()
				f.purge(limits)
				require.Zero(t, f.count(`SELECT count(*) FROM port_scans`))
				check()
			})
		})
	}
}

func TestMergeHosts_PreviousPeriodClosure(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
		at := time.Now().Truncate(time.Microsecond).Add(-time.Hour)
		f.set(m.a, `ip_vacated = true`)
		f.set(m.b, `ip_address = '`+mergeIPA+`'`)
		require.True(t, f.store(m.b, mergeIPA, f.read(at), PortScan{Port: 443, State: PortStateClosed}))
		f.set(m.b, `ip_vacated=true`)
		f.set(m.a, `ip_vacated=false`)
		require.True(t, f.store(m.a, mergeIPA, f.read(at), product(443, "GitLab")))
		f.merge(t, m.target, m.source)
		check := func() {
			t.Helper()
			assert.Equal(t, []string{"443/tcp http GitLab"}, f.services())
			assert.Len(t, f.resolve(m.target).Identity.Software, 1)
		}
		check()
		f.purge(RetentionLimits{MaxAgeDays: 1})
		check()
	})
}

func TestMergeHosts_VirtualHosts(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
		repo := NewIdentityRepository(f.db)
		observe := func(id uuid.UUID, ip, route string) {
			t.Helper()
			_, err := repo.Host(f.ctx, id, &identity.Observation{
				Subject: identity.Subject{Address: ip, Port: 443, Transport: ProtocolTCP, VirtualHost: route},
				State:   "open", ObservedAt: time.Now().Truncate(time.Microsecond),
				Evidence: []identity.Evidence{{Signal: "imported-application", Name: "GitLab"}},
			})
			require.NoError(t, err)
		}
		observe(m.a, mergeIPA, "one.example")
		observe(m.a, mergeIPA, "two.example")
		observe(m.b, mergeIPB, "one.example")
		assert.Zero(t, f.count(`SELECT count(*) FROM current_ports`))
		f.merge(t, m.target, m.source)
		check := func(want []string) {
			t.Helper()
			software := f.resolve(m.target).Identity.Software
			got := make([]string, 0, len(software))
			for i := range software {
				a := &software[i]
				assert.Equal(t, identity.AnswerAccepted, a.State)
				assert.Equal(t, mergeIPA, a.Scope.Address)
				got = append(got, a.Scope.VirtualHost)
			}
			assert.ElementsMatch(t, want, got)
		}
		check([]string{"one.example", "two.example"})
		f.listener(m.target, 443, "closed", time.Now().Truncate(time.Microsecond))
		f.listener(m.target, 443, "open", time.Now().Truncate(time.Microsecond))
		check(nil)
		observe(m.target, mergeIPA, "two.example")
		check([]string{"two.example"})
		assert.Equal(t, 4, f.count(`SELECT count(*) FROM identity_observations o WHERE o.virtual_host <> ''`))
	})
}

func TestMergeHosts_ListenerTimes(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		f.decided(t, m.a, softwareChoice(mergeIPA, "Current", 443))
		f.listener(m.a, 443, "closed", now.Add(-3*time.Hour))
		f.listener(m.a, 443, "open", now.Add(-2*time.Hour))
		f.listener(m.b, 443, "closed", now.Add(-time.Hour))
		before := f.input(m.a, defaultRules(t))
		want := []identity.PortState{{
			Endpoint: identity.Endpoint{Address: mergeIPA, Transport: ProtocolTCP, Port: 443},
			Period:   before.Host.Period, OpenedAt: now.Add(-2 * time.Hour), ClosedAt: now.Add(-3 * time.Hour),
		}}
		require.Equal(t, want, utcPorts(before.Ports))
		f.merge(t, m.target, m.source)
		assert.Equal(t, want, utcPorts(f.input(m.target, defaultRules(t)).Ports))
		f.purge(RetentionLimits{MaxAgeDays: 1})
		assert.Equal(t, want, utcPorts(f.input(m.target, defaultRules(t)).Ports))
	})
}

func TestMergeHosts_RetiredAdapter(t *testing.T) {
	f := newMergeFixture(t)
	rules := adapterRules(t)
	const seen = ", device_type='printer', mac_address='02:00:00:00:00:a1'"
	const old = mergeRoleStale + seen + ", vendor='Example Adapters'"
	f.mergeDirections(t, mergeRoleUp+seen, old, func(t *testing.T, m mergePair) {
		f.set(m.b, "mac_source='arp'")
		f.exec("SELECT record_adapter_sighting(ip_address,mac_address,vendor,now(),NULL) FROM hosts WHERE id=$1", m.b)
		f.exec(`INSERT INTO host_known_macs(host_id,mac_address) SELECT id,mac_address FROM hosts WHERE id=$1`, m.b)
		assert.Empty(t, f.reported(m.a, rules))
		require.Equal(t, []string{"mac-vendor|hint||hp-printers|"}, f.reported(m.b, rules))
		f.merge(t, m.target, m.source)
		assert.Empty(t, f.reported(m.target, rules))
	})
}

func TestMergeHosts_AdapterAtKeptAddress(t *testing.T) {
	f := newMergeFixture(t)
	const mac, vendor = "02:00:5e:00:53:42", "Beijing Roborock Technology"
	const adapter = ", mac_address='" + mac + "', mac_source='arp'"
	const live = mergeRoleUp + adapter + ", device_type='appliance', vendor='" + vendor + "'"
	for _, tc := range []struct {
		name     string
		age      time.Duration
		accepted bool
	}{
		{"no sighting at kept address", 0, false},
		{"only retired address fresh", 90 * 24 * time.Hour, false},
		{"both fresh but retired address newer", 3 * time.Hour, true},
		{"same time", 2 * time.Hour, true},
		{"kept address newer", time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mergeDirections(t, live, mergeRoleStale+adapter, func(t *testing.T, m mergePair) {
				at := time.Now().UTC().Truncate(time.Microsecond)
				f.exec(`UPDATE address_periods SET changed_at=$1`, at.Add(-100*24*time.Hour))
				seen := at.Add(-tc.age)
				if tc.age != 0 {
					f.scanAdapter(mergeIPA, mac, seen)
					f.exec("UPDATE adapter_sightings SET vendor=$1 WHERE host_id=$2", vendor, m.a)
				}
				f.scanAdapter(mergeIPB, mac, at.Add(-2*time.Hour))
				// A stays up and holds the address in either merge direction.
				f.set(m.b, "status='gone'")
				f.reverseAnswer(mergeIPA, at, "roborock-vacuum-z9876.example")
				f.reverseAnswer(mergeIPA, time.Now())
				f.merge(t, m.target, m.source)
				names := f.evidence(m.target).ReverseNames
				require.Len(t, names, 1)
				assert.Equal(t, at, names[0].ObservedAt.UTC())
				answer := func() identity.Answer { return f.resolve(m.target).Identity.Hardware }
				// DHCP still needs the full history, even if the only sighting
				// came from the retired address.
				other := at.Add(-2 * time.Hour)
				first, last := other, other
				if tc.age != 0 && seen.Before(first) {
					first = seen
				}
				if tc.age != 0 && seen.After(last) {
					last = seen
				}
				assert.Equal(t, 1, f.count(`SELECT count(*) FROM host_known_macs
					WHERE host_id=$1 AND mac_address=$2 AND first_seen=$3 AND last_seen=$4`,
					m.target, mac, first, last))
				got := answer()
				if tc.accepted && m.target == m.a {
					require.Equal(t, identity.AnswerAccepted, got.State)
					require.NotNil(t, got.Evidence)
					assert.Equal(t, &seen, got.Evidence.AdapterObservedAt)
				} else {
					assert.Equal(t, identity.AnswerUnidentified, got.State)
					assert.Equal(t, []string{"roborock"}, suggested(&got))
					assert.Equal(t, identity.SupportNotAssessed, got.Support)
				}
				// A third record with no MAC must not turn host activity
				// into a new sighting of the adapter.
				third := f.record(t, "192.0.2.30", mergeRoleStale)
				f.merge(t, m.target, third)
				assert.Equal(t, got, answer())
				_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
					IPAddress: mergeIPA, MACAddress: mac, Vendor: vendor, Method: "arp", Status: "up",
				}, "192.0.2.0/24", nil, false)
				require.NoError(t, err)
				after := answer()
				require.Equal(t, identity.AnswerAccepted, after.State)
				assert.Equal(t, "roborock", valueOrEmpty(after.ProductID))
				require.NotNil(t, after.Evidence)
				require.NotNil(t, after.Evidence.AdapterObservedAt)
				assert.True(t, after.Evidence.AdapterObservedAt.After(at))
			})
		})
	}
}

func TestMergeHosts_AdapterTime(t *testing.T) {
	f := newMergeFixture(t)
	rules := adapterRules(t)
	const live = mergeRoleUp + ", device_type='printer', vendor='Example Adapters', mac_address='02:00:00:00:00:a1'"
	const old = mergeRoleStale + ", last_observed_at=now(), last_unobserved_seen_at=NULL"
	f.mergeDirections(t, live, old, func(t *testing.T, m mergePair) {
		at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
		check := func(id uuid.UUID, want time.Time) {
			t.Helper()
			in := f.input(id, rules)
			var times []time.Time
			for i := range in.Reports {
				r := &in.Reports[i]
				if r.Source == SourceAdapter {
					times = append(times, r.ObservedAt)
				}
			}
			if want.IsZero() {
				assert.Empty(t, times)
			} else {
				assert.Equal(t, []time.Time{want}, times)
			}
		}
		f.exec(`UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2`, at.Add(-time.Hour), mergeIPA)
		read := f.read(at)
		read.MAC = "02:00:00:00:00:a1"
		f.scanAdapter(mergeIPA, read.MAC, at)
		f.exec("UPDATE adapter_sightings SET vendor=$1 WHERE host_id=$2", "Example Adapters", m.a)
		require.True(t, f.scanned(m.a, mergeIPA, read, 443, "closed"))
		check(m.a, at)
		f.merge(t, m.target, m.source)
		check(m.target, into(m, at, time.Time{}))
		// A late remote answer for this period is still usable, even
		// though it predates the other host's last answer.
		late := f.read(at.Add(time.Minute))
		late.MAC = read.MAC
		owner, err := f.hosts.RecordLateSighting(f.ctx, mergeIPA, late)
		require.NoError(t, err)
		require.Equal(t, m.target, owner)
		require.True(t, f.scanned(owner, mergeIPA, late, 80, "closed"))
		// A randomized MAC label preserves a maker already seen on this
		// adapter. A merge cannot transfer one from the retired host.
		want := into(m, late.ObservedAt, time.Time{})
		check(owner, want)
		assert.True(t, f.evidence(owner).Adapter.ObservedAt.Equal(late.ObservedAt))
		f.mdns(owner, mergeIPA, "iPhone15,4", at.Add(2*time.Minute))
		check(owner, want)
		f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES ($1,'02:00:00:00:00:b1')`, owner)
		check(owner, time.Time{})
		f.exec(`DELETE FROM host_mac_conflicts WHERE host_id=$1`, owner)
		f.reclaim(owner)
		require.False(t, f.scanned(owner, mergeIPA, late, 22, "open"))
		check(owner, time.Time{})
	})
}

func TestMergeHosts_PortHistory(t *testing.T) {
	f := newMergeFixture(t)
	for _, retained := range []bool{false, true} {
		t.Run(map[bool]string{false: "live", true: "retained"}[retained], func(t *testing.T) {
			f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
				first := f.job("completed", 300*24, "first")
				var opened time.Time
				require.NoError(t, f.db.GetContext(f.ctx, &opened,
					"SELECT started_at FROM scan_jobs WHERE id=$1", first))
				f.port(first, m.b, 443, "open", "old")
				f.port(f.job("completed", 60, "current"), m.a, 443, "open", "current")
				for i := range 19 {
					f.port(f.job("completed", 30+i, "other"), m.b, 443, "open", "other")
				}
				limits := RetentionLimits{MaxAgeDays: 1}
				if retained {
					f.purge(limits)
				}
				f.merge(t, m.target, m.source)
				check := func() {
					t.Helper()
					assert.Equal(t, []string{"current"}, f.texts(t, `SELECT service_version FROM `+
						hostPortsSQL("service_version")+` p WHERE host_id=$1 AND identifies`, m.target))
				}
				if !retained {
					assert.Equal(t, 21, f.count(`SELECT count(*) FROM port_scans WHERE host_id=$1`, m.target))
					check()
					f.purge(limits)
				}
				check()
				assert.Equal(t, 1, f.count(`SELECT count(*) FROM retained_port_states WHERE host_id=$1
					AND first_open_job_id=$2 AND first_open_at=$3`, m.target, first, opened))
			})
		})
	}
}

func TestMergeHosts_SameJobKeepsOwnedPort(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
		job := f.job("completed", 2, "both")
		f.port(job, m.a, 443, "open", "current")
		f.port(job, m.b, 443, "open", "other")
		f.merge(t, m.target, m.source)
		assert.Equal(t, []string{"current"}, f.texts(t,
			`SELECT service_version FROM port_scans WHERE host_id=$1 AND job_id=$2`, m.target, job))
	})
}

func TestProductDuringMACConflict(t *testing.T) {
	f := newMergeFixture(t)
	id := f.record(t, mergeIPA, mergeRoleUp)
	require.True(t, f.store(id, mergeIPA, f.read(time.Now().Truncate(time.Microsecond)), product(443, "GitLab")))
	before := f.resolve(id).Identity.Software
	require.Len(t, before, 1)
	f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES ($1,'02:00:00:00:00:b2')`, id)
	assert.Empty(t, f.resolve(id).Identity.Software)
	report, err := NewIdentityRepository(f.db).Host(f.ctx, id, nil)
	require.NoError(t, err)
	require.Len(t, report.History, 1)
	assert.Empty(t, report.Findings)
}

func TestMergePreservesRegularPortCoverageForItsAddress(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp, mergeRoleUp, func(t *testing.T, m mergePair) {
		for _, id := range []uuid.UUID{m.target, m.source} {
			f.exec(`UPDATE hosts SET regular_port_scan = ROW(ip_address, mac_address,
				now(), address_period(ip_address))::evidence_origin,
				regular_port_scan_no_open = (id = $2) WHERE id = $1`, id, m.target)
		}
		f.merge(t, m.target, m.source)
		var owns, noOpen bool
		require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT
			(regular_port_scan).address = ip_address AND (regular_port_scan).period = address_period(ip_address),
			regular_port_scan_no_open FROM hosts WHERE id = $1`, m.target).Scan(&owns, &noOpen))
		assert.True(t, owns, "the retained address keeps its own coverage")
		assert.True(t, noOpen, "coverage and its result move together")
	})
}
