//go:build integration

package services

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

var sensorRule = evidencerules.LocalRule{ID: "local-sensor", YAML: `
product: {kind: hardware, id: local-sensor, name: Lab sensor, vendor: Example Labs}
rules:
  - {signal: hostname, operator: prefix, pattern: sensor-}
  - {signal: os_text, operator: exact, pattern: Sensor OS}
  - {signal: os_family, operator: exact, pattern: Embedded}
  - {signal: os_class, operator: exact, pattern: sensor}
  - {signal: snmp_text, operator: exact, pattern: Lab sensor}
  - {signal: snmp_oid, operator: exact, pattern: '.1.3.6.1.4.1.32473'}
  - {signal: mac_vendor, operator: exact, pattern: Example Labs}`}

// seedSensors gives every host two independent names, a detection, an SNMP
// response, a port observation and an adapter sighting.
func (s *storedInventory) seedSensors(count int, at time.Time) {
	s.t.Helper()
	s.exec(`INSERT INTO hosts(id,ip_address,mac_address,vendor,status,mac_source)
		SELECT gen_random_uuid(), '198.18.0.0'::inet + n, ('02' || lpad(to_hex(n),10,'0'))::macaddr,
		       'Example Labs', 'up','arp' FROM generate_series(1,$1::int) n`, count)
	s.exec(`UPDATE address_periods SET changed_at = $1::timestamptz - interval '1 hour'`, at)
	s.exec(`SELECT record_adapter_sighting(ip_address,mac_address,vendor,$1,pg_current_snapshot()) FROM hosts`, at)
	s.exec(`INSERT INTO reverse_name_observations (ip_address, period, observed_at, names)
		SELECT ip_address, period, $1, ARRAY['sensor-dns.example'] FROM address_periods`, at)
	s.exec(`INSERT INTO identity_observations
		(host_id,address,observed_mac,period,source,state,evidence,observed_at,probe_state)
		SELECT id,ip_address,mac_address,address_period(ip_address),source,state,evidence,$1,0
		FROM hosts CROSS JOIN (VALUES
		    ('mdns.name','collected','[{"Source":"mdns.name","Value":"sensor-mdns.local"}]'::jsonb),
		    ('host-os','','[{"signal":"os","family":"Embedded","name":"Sensor OS","device_class":"sensor"}]'::jsonb)
		) o(source,state,evidence)`, at)
	s.exec(`INSERT INTO host_snmp_data(host_id,sys_descr,sys_object_id,origin)
		SELECT id, 'Lab sensor', '.1.3.6.1.4.1.32473',
		       ROW(ip_address,mac_address,$1,address_period(ip_address))::evidence_origin FROM hosts`, at)
	s.exec(`SELECT record_port_state(ROW(ip_address,mac_address,$1,address_period(ip_address))::evidence_origin,
		161,'udp','open',NULL,gen_random_uuid()) FROM hosts`, at)
}

// BenchmarkStoredRulePreview includes the snapshot reads, conversion and both
// evaluations. Only setup and migrations are outside the timed loop.
func BenchmarkStoredRulePreview(b *testing.B) {
	for _, tc := range []struct {
		name         string
		hosts, ports int
	}{{"one-host", 1, 4096}, {"inventory", 5000, 1}} {
		b.Run(tc.name, func(b *testing.B) {
			s := newStoredInventory(b)
			s.seedSensors(tc.hosts, time.Now().Add(-time.Hour))
			s.exec(`INSERT INTO port_banners(id,host_id,port,protocol,http_title,raw_banner,origin)
				SELECT gen_random_uuid(), id, n, 'tcp', 'Sensor console', repeat('x',512),
				       ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
				FROM hosts CROSS JOIN generate_series(1,$1::int) n`, tc.ports)
			request := LocalRuleRequest{Action: LocalRuleUpsert, Rule: &sensorRule, Revision: s.List().Revision}
			b.ReportAllocs()
			for b.Loop() {
				s.previews = localRulePreviews{}
				result, err := s.Preview(b.Context(), "bench", request)
				require.NoError(b, err)
				require.Equal(b, tc.hosts, result.Impact.Evaluated)
			}
		})
	}
}

// A detection survives a pin. Its three fields come from the same scan, and
// both fields of the SNMP answer have the time of that answer alone.
func TestStoredHostSignals(t *testing.T) {
	s := newStoredInventory(t)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	s.seedSensors(1, at)
	ids, err := s.hosts.ListHostIDsAfter(t.Context(), uuid.Nil, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	s.exec(`UPDATE hosts SET os_source='manual', os_family='Other', os_name='Pinned',
		hostname='typed', hostname_source='manual', mdns_name='copied'`)
	s.exec(`UPDATE reverse_name_observations SET observed_at=$1`, at.Add(time.Minute))
	s.exec(`UPDATE host_snmp_data SET origin.observed_at=$1`, at.Add(2*time.Minute))
	proposal, err := s.Preview(t.Context(), "user", LocalRuleRequest{
		Action: LocalRuleUpsert, Revision: s.List().Revision, Rule: &sensorRule, TargetHost: id,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, proposal.Impact.Affected)
	require.NoError(t, s.Confirm(t.Context(), "user", proposal.Handle))

	for _, source := range []string{"manual", "confirmed"} {
		s.exec(`UPDATE hosts SET os_source=$1`, source)
		lookup, err := s.Lookup(t.Context(), id)
		require.NoError(t, err)
		require.Len(t, lookup.Matches, 1)
		got := make([]string, 0, len(lookup.Matches[0].Evidence))
		reads := make(map[string]string)
		for _, e := range lookup.Matches[0].Evidence {
			assert.Equal(t, "198.18.0.1", e.Subject.Address)
			assert.Zero(t, e.Subject.Port)
			reads[e.ObservationID] = e.ReportedBy
			got = append(got, fmt.Sprintf("%s %s %s %s %t", e.ReportedBy, e.Signal, e.Value,
				e.ObservedAt.Sub(at), e.Supporting))
		}
		assert.Len(t, reads, 5)
		assert.ElementsMatch(t, []string{
			"mdns.name hostname sensor-mdns.local 0s false", "dns.reverse hostname sensor-dns.example 1m0s false",
			"host-os os_text Sensor OS 0s false", "host-os os_family Embedded 0s true",
			"host-os os_class sensor 0s true", "mac-vendor mac_vendor Example Labs 0s true",
			"snmp snmp_text Lab sensor 2m0s false", "snmp snmp_oid .1.3.6.1.4.1.32473 2m0s false",
		}, got)
	}
	reports, err := s.Reports(t.Context(), ids, time.Now())
	require.NoError(t, err)
	assert.Len(t, reports.Hosts[id], 4, "one report for each identifying read")
	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db), s.IdentityCatalog)
	identities, err := service.Identities(t.Context(), ids, time.Now())
	require.NoError(t, err)
	hardware := identities[id].Hardware
	assert.Equal(t, identity.AnswerUnidentified, hardware.State)
	require.Len(t, hardware.Suggestions, 1)
	assert.Equal(t, sensorRule.ID, *hardware.Suggestions[0].ProductID)

	// Older than the window, after its end, or no longer this address's owner.
	assert.Empty(t, s.evidence(id, at.Add(31*storedDay)).Observations)
	assert.Empty(t, s.evidence(id, at.Add(-time.Second)).Observations)
	s.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, storedOtherMAC)
	assert.Empty(t, s.signals(id))
	s.exec(`DELETE FROM host_mac_conflicts WHERE host_id=$1`, id)
	s.exec(`UPDATE hosts SET mac_address=$1`, storedOtherMAC)
	s.exec(`UPDATE hosts SET mac_address='02:00:00:00:00:01'`)
	assert.Empty(t, s.signals(id), "an old period cannot revive, even with the original MAC")
}

func TestStoredHostReadBoundaries(t *testing.T) {
	s := newStoredInventory(t)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	s.seedSensors(1, at)
	ids, err := s.hosts.ListHostIDsAfter(t.Context(), uuid.Nil, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	s.exec(`SELECT record_port_state(ROW(ip_address,mac_address,$1,address_period(ip_address))::evidence_origin,
		161,'udp','closed',NULL,gen_random_uuid()) FROM hosts`, at.Add(time.Minute))
	assert.Equal(t, []string{"dns.reverse hostname", "host-os os_class", "host-os os_family", "host-os os_text",
		"mac-vendor mac_vendor", "mdns.name hostname"}, s.signals(id), "only SNMP has a port")

	s.exec(`UPDATE reverse_name_observations SET period=period-1`)
	assert.NotContains(t, s.signals(id), "dns.reverse hostname", "the lookup must belong to the current period")
	s.exec(`UPDATE address_ports SET mac=$1`, storedOtherMAC)
	s.exec(`DELETE FROM adapter_sightings`)
	s.exec(`UPDATE identity_observations SET observed_mac=$1`, storedOtherMAC)
	assert.Empty(t, s.signals(id))
	s.exec(`UPDATE identity_observations SET observed_mac=NULL, period=NULL`)
	assert.Empty(t, s.signals(id), "unknown origin")

	// No detection, lookup or SNMP read with a time. Display values cannot date them.
	s.exec(`UPDATE hosts SET os_name='Sensor OS', os_family='Embedded', os_source='confirmed', mdns_name='copied'`)
	s.exec(`DELETE FROM address_ports`)
	s.exec(`UPDATE host_snmp_data SET origin.observed_at=NULL`)
	s.exec(`INSERT INTO host_dns_records(host_id,record_type,value) VALUES($1,'PTR','copied.example')`, id)
	assert.Empty(t, s.signals(id))
}

func TestReverseRuleNamesFollowTheLastPositiveLookup(t *testing.T) {
	s := newStoredInventory(t)
	const ip = "192.0.2.19"
	id := s.host(ip)
	dns := db.NewDNSCacheRepository(s.db)
	read, err := dns.BeginRead(t.Context())
	require.NoError(t, err)
	answer := db.DNSCacheAnswer{StartedAt: read.ObservedAt, Snapshot: read.Snapshot,
		Direction: "reverse", LookupKey: ip,
		Values: []string{"old.example"}, TTLSeconds: 60}
	require.NoError(t, dns.Replace(t.Context(), &answer))
	assert.Equal(t, []string{"dns.reverse hostname"}, s.signals(id))
	answer.StartedAt = time.Now().UTC().Truncate(time.Microsecond)
	answer.Values = []string{"sensor-a.example", "sensor-b.example"}
	require.NoError(t, dns.Replace(t.Context(), &answer))
	observations := s.evidence(id, time.Now()).Observations
	require.Len(t, observations, 2)
	for i, name := range answer.Values {
		assert.Equal(t, []string{name}, observations[i].Signals[evidencerules.SignalHostname])
	}
	// One pattern cannot span two names in the same lookup.
	joined := evidencerules.LocalRule{ID: "local-joined", YAML: `
product: {kind: hardware, id: local-joined, name: Joined, vendor: Example Labs}
rules: [{signal: hostname, operator: regex, pattern: 'sensor-a.*sensor-b'}]`}
	s.withRules(joined)
	lookup, err := s.Lookup(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
	failure := "timed out"
	answer.StartedAt = time.Now()
	answer.Values, answer.LastError = nil, &failure
	require.NoError(t, dns.Replace(t.Context(), &answer))
	assert.Equal(t, observations, s.evidence(id, time.Now()).Observations)
}

func TestStoredDetectionAcrossRuleLayers(t *testing.T) {
	s := newStoredInventory(t)
	at := time.Now().Add(-time.Hour)
	s.seedSensors(1, at)
	s.exec(`UPDATE identity_observations SET evidence='[{"signal":"os","name":"Synology DiskStation DSM 7"}]'
		WHERE source='host-os'`)
	ids, err := s.hosts.ListHostIDsAfter(t.Context(), uuid.Nil, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	bundled, err := s.Lookup(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, bundled.Matches, 1)
	assert.Equal(t, "synology-dsm", bundled.Matches[0].ProductID)
	assert.Equal(t, evidencerules.SourceBundled, bundled.Matches[0].Source)
	// Same detection under the sample administrator override and a private rule.
	setup := setupLocalRules(t)
	s.LocalRuleService = NewLocalRuleService(setup.store, NewLocalRuleReader(s.hosts, db.NewIdentityRepository(s.db)))
	s.withRules(evidencerules.LocalRule{ID: "local-site", YAML: `
product: {kind: os, id: local-site, name: Site OS, vendor: Example Labs}
rules: [{signal: os_text, operator: contains, pattern: DiskStation}]`})
	lookup, err := s.Lookup(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, lookup.Matches, 2)
	assert.Equal(t, evidencerules.SourceAdministrator, lookup.Matches[0].Source)
	assert.Equal(t, evidencerules.SourcePrivate, lookup.Matches[1].Source)
	for _, match := range lookup.Matches {
		assert.Equal(t, bundled.Matches[0].Evidence, match.Evidence)
	}
	assert.Equal(t, identity.SuggestionsConflicting, lookup.Identity.OS.SuggestionState)

	// Contribution impact uses the public rules, including the same detection.
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), "198.18.0.1",
		s.banner(id, at, "", "Example Labs Orbit R9")))
	request := orbitContribution()
	request.Target = id
	contributions := NewRuleContributionService(s.LocalRuleService.evidence)
	report, err := contributions.Report(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, report.Export)
	_, results, err := contributions.Impact(t.Context(), request, report.Export.Patch)
	require.NoError(t, err)
	require.Len(t, results.Target.Before.Suggestions, 1)
	assert.Equal(t, "synology-dsm", results.Target.Before.Suggestions[0].Products[0].ID)
	require.Len(t, results.Target.After.Suggestions, 2)
}

func TestImportedVendorMatches(t *testing.T) {
	ctx := t.Context()
	s := newStoredInventory(t).withRules(evidencerules.LocalRule{ID: "local-meter", YAML: `
product: {kind: hardware, id: local-meter, name: Lab meter, vendor: Märk Labs}
rules:
  - {signal: hostname, operator: prefix, pattern: meter-}
  - {signal: mac_vendor, operator: exact, pattern: Märk Labs}`})
	report := fmt.Sprintf(`<nmaprun start="%d"><host><status state="up"/>
		<address addr="192.0.2.18" addrtype="ipv4"/>
		<address addr="%s" addrtype="mac" vendor="M&#xc3;&#xa4;rk Labs"/>
		</host><runstats><finished exit="success"/><hosts up="1" down="5" total="6"/></runstats></nmaprun>`,
		time.Now().Add(-time.Minute).Unix(), storedMAC)
	_, err := discovery.NewEngine(s.db).ImportReport(ctx, discovery.ImportInput{
		Network: "192.0.2.16/29", Method: "arp", Report: []byte(report),
	})
	require.NoError(t, err)
	// A saved exclusion of the literal old spelling must not exclude the new one.
	filter := &db.HostFilters{Vendor: "Märk", Expr: &db.FilterExpr{Field: "vendor", Cmp: "is_not", Value: "MÃ¤rk Labs"}}
	hosts, _, err := s.hosts.ListHosts(ctx, filter, 0, 10)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	id := hosts[0].ID
	lookup, err := s.Lookup(ctx, id)
	require.NoError(t, err)
	require.Len(t, lookup.Candidates, 1)
	assert.Equal(t, evidencerules.SignalMACVendor, lookup.Candidates[0].Evidence[0].Signal)

	groups := db.NewGroupRepository(s.db)
	group, err := groups.CreateGroup(ctx, db.CreateGroupInput{Name: "Meters"})
	require.NoError(t, err)
	_, err = groups.AddHostsToGroup(ctx, group.ID, []uuid.UUID{id})
	require.NoError(t, err)
	members, _, err := groups.GetGroupMembers(ctx, group.ID, 0, 10, "")
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.NotNil(t, members[0].Vendor)
	assert.Equal(t, "Märk Labs", *members[0].Vendor)
}

// A port result may copy the stored adapter. Only a separate MAC sighting
// supplies the vendor as supporting evidence.
func TestStoredVendorOnlySupports(t *testing.T) {
	s := newStoredInventory(t).withRules(sensorRule)
	id := s.host("192.0.2.38")
	s.exec(`UPDATE hosts SET vendor='Example Labs', last_observed_at=now(), last_unobserved_seen_at=NULL`)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	assert.Empty(t, s.signals(id), "last_observed_at alone cannot date the adapter")
	s.port(id, "closed", at)
	assert.Empty(t, s.signals(id))
	s.exec(`UPDATE address_periods SET changed_at=$1`, at.Add(-time.Hour))
	s.exec(`UPDATE hosts SET mac_source='arp'`)
	s.exec(`SELECT record_adapter_sighting(ip_address,mac_address,vendor,$1,pg_current_snapshot()) FROM hosts`, at)
	lookup, err := s.Lookup(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
	assert.Empty(t, lookup.Identity.Hardware.Suggestions)
	require.Len(t, lookup.Candidates, 1)
	require.Len(t, lookup.Candidates[0].Evidence, 1)
	seen := lookup.Candidates[0].Evidence[0]
	assert.Equal(t, evidencerules.SignalMACVendor, seen.Signal)
	assert.True(t, seen.Supporting)
	assert.Equal(t, at, seen.ObservedAt)
	s.exec(`UPDATE hosts SET mac_address=$1`, storedOtherMAC)
	assert.Empty(t, s.signals(id))

	// Saving a name copies the stored MAC. It cannot date the adapter.
	read := s.began(at.Add(time.Minute))
	s.saved(s.hosts.UpdateMDNSInfo(t.Context(), id, db.IPAddr{IP: net.ParseIP("192.0.2.38")},
		db.MDNSInfo{Name: "other.local", Snapshot: read.Snapshot, ObservedAt: read.ObservedAt}))
	lookup, err = s.Lookup(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, lookup.Candidates)
}
