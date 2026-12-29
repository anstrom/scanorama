//go:build integration

package services

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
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
// response and a port observation with the host's MAC.
func (s *storedInventory) seedSensors(count int, at time.Time) {
	s.t.Helper()
	s.exec(`INSERT INTO hosts(id,ip_address,mac_address,vendor,status)
		SELECT gen_random_uuid(), '198.18.0.0'::inet + n, ('02' || lpad(to_hex(n),10,'0'))::macaddr,
		       'Example Labs', 'up' FROM generate_series(1,$1::int) n`, count)
	s.exec(`UPDATE address_periods SET changed_at = $1::timestamptz - interval '1 hour'`, at)
	s.exec(`INSERT INTO dns_cache(direction,lookup_key,resolved_value,resolved_at)
		SELECT 'reverse', host(ip_address), 'sensor-dns.example', $1 FROM hosts`, at)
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
