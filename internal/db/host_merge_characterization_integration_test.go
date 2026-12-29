//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests record what a merge does today, including what looks wrong. They
// passed before the merge policies were extracted (#2097) and must keep passing
// unchanged until an issue changes an outcome on purpose. TestMergeHosts_Known
// tests hold the outcomes reported as bugs for #2160.

// Where a column of the merged host comes from.
const (
	fromTarget  = "target"
	fromAddress = "address" // the record whose address survives
	fromStatus  = "status"  // set by the trigger on a status change
	combined    = "combined"
)

// mergedColumns has every active column of hosts: one added later fails the test below
// until its merge rule is decided.
var mergedColumns = map[string]string{
	"id": fromTarget, "discovery_method": fromTarget, "knowledge_score": fromTarget,
	"ip_address": fromAddress, "ip_vacated": fromAddress, "status": fromAddress, "is_vip": fromAddress,
	"vip_reason": fromAddress, "timeout_count": fromAddress, "last_timeout_at": fromAddress,
	"status_changed_at": fromStatus, "previous_status": fromStatus,
	"mac_address": fromAddress, "mac_source": fromAddress, "vendor": fromAddress,
	"hostname": fromTarget, "hostname_source": fromTarget, "custom_name": fromTarget,
	"mdns_name": fromTarget, "mdns_model": fromTarget, "mdns_osxvers": fromTarget,
	"os_family": fromTarget, "os_name": fromTarget, "os_version": fromTarget, "os_confidence": fromTarget,
	"os_detected_at": fromTarget, "os_method": fromTarget, "os_details": fromTarget, "os_source": fromTarget,
	"hardware_override": fromTarget, "device_type": fromTarget, "device_type_source": fromTarget,
	"device_type_confidence": fromTarget, "device_type_evidence": fromTarget,
	"product_confirmation_status": fromTarget, "product_confirmation_id": fromTarget,
	"product_confirmation_model": fromTarget, "product_confirmation_reason": fromTarget,
	"product_confirmed_at": fromTarget,
	"notes":                combined, "tags": combined,
	"ignore_scanning": combined, "exclude_scheduled_scans": combined,
	"first_seen": combined, "last_seen": combined, "last_observed_at": combined, "last_unobserved_seen_at": combined,
	"discovery_count": combined, "last_port_scan_at": combined, "last_port_scan_ports": combined,
	"response_time_ms": combined, "response_time_min_ms": combined, "response_time_max_ms": combined,
	"response_time_avg_ms": combined, "response_time_count": combined, "response_time_sum_ms": combined,
}

// Two records that disagree on everything, both with answers of an operator.
const (
	mergeRecordA = `first_seen = '2026-01-10T00:00:00Z', last_seen = '2026-03-01T12:00:00Z',
		last_observed_at = '2026-03-01T07:00:00Z', last_unobserved_seen_at = '2026-03-01T11:00:00Z',
		discovery_method = 'arp', knowledge_score = 20, timeout_count = 1, last_timeout_at = '2026-02-01T00:00:00Z',
		mac_address = '02:00:00:00:00:a1', mac_source = 'arp', vendor = 'Vendor A',
		hostname = 'a.example', hostname_source = 'manual', custom_name = 'Record A',
		mdns_name = 'a.local', mdns_model = 'ModelA', mdns_osxvers = '23',
		os_family = 'BSD', os_name = 'pfSense', os_version = '2.7', os_confidence = 100, os_method = 'manual',
		os_detected_at = '2026-01-11T00:00:00Z', os_details = '{"manual_reason": "a"}', os_source = 'manual',
		hardware_override = 'physical', device_type = 'firewall', device_type_source = 'manual',
		device_type_confidence = 100, device_type_evidence = '[{"source": "a"}]',
		product_confirmation_status = 'confirmed', product_confirmation_id = 'wiim-pro',
		product_confirmation_model = 'Model A', product_confirmation_reason = 'reason a',
		product_confirmed_at = '2026-01-12T00:00:00Z',
		notes = 'Note A', tags = '{shared,only-a}', ignore_scanning = TRUE, exclude_scheduled_scans = FALSE,
		discovery_count = 3, last_port_scan_at = '2026-02-10T00:00:00Z', last_port_scan_ports = 100,
		response_time_ms = 10, response_time_min_ms = 5, response_time_max_ms = 20, response_time_avg_ms = 10,
		response_time_count = 3, response_time_sum_ms = 30`
	mergeRecordB = `first_seen = '2026-01-05T00:00:00Z', last_seen = '2026-03-01T10:00:00Z',
		last_observed_at = '2026-03-01T09:00:00Z', last_unobserved_seen_at = NULL,
		discovery_method = 'icmp', knowledge_score = 60, timeout_count = 4, last_timeout_at = '2026-02-02T00:00:00Z',
		mac_address = '02:00:00:00:00:b1', mac_source = 'arp_router', vendor = 'Vendor B',
		hostname = 'b.example', hostname_source = 'manual', custom_name = 'Record B',
		mdns_name = 'b.local', mdns_model = 'ModelB', mdns_osxvers = '24',
		os_family = 'Embedded', os_name = 'RouterOS', os_version = '7', os_confidence = 90, os_method = 'nmap',
		os_detected_at = '2026-01-21T00:00:00Z', os_details = '{"name": "b"}', os_source = 'confirmed',
		hardware_override = 'virtual', device_type = 'router', device_type_source = 'confirmed',
		device_type_confidence = 80, device_type_evidence = '[{"source": "b"}]',
		product_confirmation_status = 'confirmed', product_confirmation_id = 'devialet',
		product_confirmation_model = 'Model B', product_confirmation_reason = 'reason b',
		product_confirmed_at = '2026-01-22T00:00:00Z',
		notes = 'Note B', tags = '{shared,only-b}', ignore_scanning = FALSE, exclude_scheduled_scans = TRUE,
		discovery_count = 5, last_port_scan_at = '2026-02-20T00:00:00Z', last_port_scan_ports = 1000,
		response_time_ms = 40, response_time_min_ms = 30, response_time_max_ms = 50, response_time_avg_ms = 41,
		response_time_count = 1, response_time_sum_ms = 41`
)

func TestMergeHosts_EveryColumn(t *testing.T) {
	f := newMergeFixture(t)
	// A target that is gone is older than the live source, so then the source
	// was seen last. Otherwise record A was.
	const gone = `status = 'gone', last_seen = '2026-02-28T00:00:00Z', last_observed_at = '2026-02-27T00:00:00Z',
		last_unobserved_seen_at = NULL`
	for name, adopts := range map[string]bool{"address kept": false, "address adopted": true} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, mergeRecordA, mergeRecordB, func(t *testing.T, m mergePair) {
				target, source := m.target, m.source
				if adopts {
					f.set(target, gone)
				}
				from, to := f.row(t, source), f.row(t, target)
				delete(to, "device_id") // Unused until #748 omits it from the baseline.
				require.Equal(t, sortedKeys(mergedColumns), sortedKeys(to), "each column needs a merge rule")
				f.merge(t, target, source)
				got := f.row(t, target)

				for column, rule := range mergedColumns {
					switch rule {
					case fromTarget:
						assert.Equal(t, to[column], got[column], column)
						// Both names were typed and both products confirmed.
						if column != "hostname_source" && column != "product_confirmation_status" {
							assert.NotEqual(t, from[column], to[column], "%s must tell the records apart", column)
						}
					case fromAddress:
						want := to[column]
						if adopts {
							want = from[column]
						}
						assert.Equal(t, want, got[column], column)
					}
				}
				if adopts {
					assert.Equal(t, HostStatusGone, got["previous_status"])
					assert.NotEqual(t, to["status_changed_at"], got["status_changed_at"])
				} else {
					assert.Equal(t, to["previous_status"], got["previous_status"])
					assert.Equal(t, to["status_changed_at"], got["status_changed_at"])
				}

				lastSeen, observed, latency := "2026-03-01T12:00:00Z", "2026-03-01T09:00:00Z", 10.0
				unobserved := any("2026-03-01T11:00:00Z")
				if adopts && target == m.a {
					// Only record B's times are left to compare with.
					lastSeen, latency, unobserved = "2026-03-01T10:00:00Z", 40, nil
				} else if adopts {
					observed = "2026-03-01T07:00:00Z"
				}
				// PostgreSQL writes a time in the zone of the session.
				at := func(column string) any {
					if got[column] == nil {
						return nil
					}
					moment, err := time.Parse(time.RFC3339Nano, got[column].(string))
					require.NoError(t, err)
					return moment.UTC().Format(time.RFC3339Nano)
				}
				assert.Equal(t, "2026-01-05T00:00:00Z", at("first_seen"))
				assert.Equal(t, lastSeen, at("last_seen"))
				assert.Equal(t, observed, at("last_observed_at"))
				assert.Equal(t, unobserved, at("last_unobserved_seen_at"))
				assert.Equal(t, "2026-02-20T00:00:00Z", at("last_port_scan_at"))
				assert.Equal(t, map[string]any{
					"notes":           into(m, "Note A\n\nNote B", "Note B\n\nNote A"),
					"tags":            []any{"only-a", "only-b", "shared"},
					"discovery_count": 8.0, "last_port_scan_ports": 1000.0,
					"ignore_scanning": true, "exclude_scheduled_scans": true,
					"response_time_ms": latency, "response_time_min_ms": 5.0, "response_time_max_ms": 50.0,
					"response_time_avg_ms": 18.0, "response_time_count": 4.0, "response_time_sum_ms": 71.0,
				}, f.row(t, target, "notes", "tags", "discovery_count", "last_port_scan_ports",
					"ignore_scanning", "exclude_scheduled_scans", "response_time_ms", "response_time_min_ms",
					"response_time_max_ms", "response_time_avg_ms", "response_time_count", "response_time_sum_ms"))
			})
		})
	}
}

// Who wins each field that is taken over whole, in both directions. The detected OS,
// MAC and vendor follow the surviving address when both records have them.
func TestMergeHosts_FieldPrecedence(t *testing.T) {
	f := newMergeFixture(t)
	const (
		a, b, neither = "a", "b", "neither"
		detectedOS    = `os_family = 'Linux', os_name = 'Linux 6.x', os_source = 'detected', os_confidence = 90,
			os_detected_at = '2026-02-02T00:00:00Z', os_details = '{"name": "Linux 6.x"}'`
		manualOS     = `os_family = 'BSD', os_name = 'pfSense', os_source = 'manual'`
		confirmedOS  = `os_family = 'Embedded', os_name = 'RouterOS', os_source = 'confirmed'`
		answered     = `product_confirmation_status = 'confirmed', product_confirmation_id = `
		inferredType = `device_type = 'server', device_type_source = 'inferred', device_type_confidence = 60`
	)
	groups := map[string][]string{
		"hostname":    {"hostname", "hostname_source"},
		"custom name": {"custom_name"},
		"OS": {"os_family", "os_name", "os_version", "os_confidence", "os_detected_at", "os_method",
			"os_details", "os_source"},
		"device type": {"device_type", "device_type_source", "device_type_confidence", "device_type_evidence"},
		"hardware":    {"hardware_override"},
		"product": {"product_confirmation_status", "product_confirmation_id", "product_confirmation_model",
			"product_confirmation_reason", "product_confirmed_at"},
		"vendor":    {"vendor"},
		"mDNS name": {"mdns_name"}, "mDNS model": {"mdns_model"}, "macOS version": {"mdns_osxvers"},
		"MAC": {"mac_address", "mac_source"},
	}
	groups["detected OS"] = groups["OS"]
	for _, tc := range []struct {
		group, name, a, b string
		intoA, intoB      string // whose value b into a and a into b leave
	}{
		{"hostname", "both typed", `hostname = 'a', hostname_source = 'manual'`,
			`hostname = 'b', hostname_source = 'manual'`, a, b},
		{"hostname", "one typed", `hostname = 'a', hostname_source = 'manual'`,
			`hostname = 'b', hostname_source = 'ptr'`, a, a},
		{"hostname", "neither typed", `hostname = 'a', hostname_source = 'cert'`,
			`hostname = 'b', hostname_source = 'ptr'`, a, b},
		{"hostname", "one unnamed", `hostname = 'a', hostname_source = 'ptr'`,
			`hostname = ' ', hostname_source = 'manual'`, a, a},
		{"hostname", "both blank", `hostname = ' ', hostname_source = 'manual'`,
			`hostname = '', hostname_source = 'ptr'`, neither, neither},
		{"custom name", "both", `custom_name = 'a'`, `custom_name = 'b'`, a, b},
		{"custom name", "one", `custom_name = 'a'`, `custom_name = NULL`, a, a},
		{"custom name", "one blank", `custom_name = 'a'`, `custom_name = ' '`, a, a},
		{"custom name", "both blank", `custom_name = ''`, `custom_name = ' '`, neither, neither},

		{"OS", "manual and confirmed", manualOS, confirmedOS, a, b},
		{"OS", "both manual", manualOS, `os_family = 'Windows', os_name = 'Windows 11', os_source = 'manual'`, a, b},
		{"OS", "manual and detected", manualOS, detectedOS, a, a},
		{"OS", "confirmed and detected", confirmedOS, detectedOS, a, a},
		{"OS", "manual without a name and detected", `os_source = 'manual'`, detectedOS, a, a},
		{"detected OS", "both detected", detectedOS, `os_family = 'Windows', os_source = 'detected'`, a, b},
		{"detected OS", "a family and only a name", detectedOS, `os_name = 'Other', os_source = 'detected'`, a, b},
		{"detected OS", "a name and only a version", `os_name = 'Other'`, `os_version = '7'`, a, b},
		{"detected OS", "a version and only details", `os_version = '7'`, `os_details = '{"accuracy": 90}'`, a, b},
		{"detected OS", "details and empty ones", `os_details = '{"accuracy": 90}'`, `os_details = '{}'`, a, b},
		{"detected OS", "empty details", `os_details = '[]'`, `os_details = 'null'`, a, b},

		{"device type", "manual and confirmed", `device_type = 'printer', device_type_source = 'manual'`,
			`device_type = 'camera', device_type_source = 'confirmed'`, a, b},
		{"device type", "manual unknown and inferred", `device_type = 'unknown', device_type_source = 'manual'`,
			inferredType, a, a},
		{"device type", "both inferred", inferredType,
			`device_type = 'nas', device_type_source = 'inferred', device_type_confidence = 95`, a, b},
		{"device type", "known and unknown", inferredType, `device_type = 'unknown', device_type_source = 'inferred',
			device_type_evidence = '[{"source": "os"}]'`, a, a},
		{"device type", "unknown with evidence and without", `device_type = 'unknown', device_type_source = 'inferred',
			device_type_evidence = '[{"source": "os"}]'`, `device_type = 'unknown', device_type_source = 'inferred',
			device_type_evidence = '[]'`, a, a},
		{"device type", "unknown and none", `device_type = 'unknown', device_type_source = 'inferred'`, ``, a, a},

		{"hardware", "both", `hardware_override = 'physical'`, `hardware_override = 'virtual'`, a, b},
		{"hardware", "unknown is an answer", `hardware_override = 'unknown'`, `hardware_override = 'virtual'`, a, b},
		{"hardware", "one", `hardware_override = 'physical'`, ``, a, a},

		{"product", "both confirmed", answered + `'wiim-pro', product_confirmation_reason = 'seen it',
			product_confirmed_at = '2026-01-01T00:00:00Z'`,
			answered + `'devialet', product_confirmation_model = 'Phantom',
			product_confirmed_at = '2026-02-01T00:00:00Z'`, a, b},
		{"product", "none is an answer", `product_confirmation_status = 'none'`, answered + `'devialet'`, a, b},
		{"product", "unknown is an answer", `product_confirmation_status = 'unknown'`, answered + `'devialet'`, a, b},
		{"product", "one", answered + `'devialet', product_confirmation_model = 'Phantom'`, ``, a, a},
		{"product", "one with an unlisted reason", ``, `product_confirmation_status = 'none',
			product_confirmation_reason = 'not listed'`, b, b},

		{"vendor", "both", `vendor = 'A'`, `vendor = 'B'`, a, b},
		{"vendor", "one empty", `vendor = 'A'`, `vendor = ''`, a, a},
		{"mDNS name", "both", `mdns_name = 'a.local'`, `mdns_name = 'b.local'`, a, b},
		{"mDNS name", "one empty", `mdns_name = 'a.local'`, `mdns_name = ''`, a, a},
		{"mDNS model", "both", `mdns_model = 'A'`, `mdns_model = 'B'`, a, b},
		{"mDNS model", "one empty", `mdns_model = 'A'`, `mdns_model = ''`, a, a},
		{"macOS version", "both", `mdns_osxvers = '23'`, `mdns_osxvers = '24'`, a, b},
		{"macOS version", "one", `mdns_osxvers = '23'`, ``, a, a},
		{"MAC", "both", `mac_address = '02:00:00:00:00:a1', mac_source = 'arp'`,
			`mac_address = '02:00:00:00:00:b1', mac_source = 'arp_router'`, a, b},
		{"MAC", "one", `mac_address = '02:00:00:00:00:a1', mac_source = 'arp'`, `mac_source = 'arp_router'`, a, a},
		{"MAC", "a source without a MAC", `mac_source = 'arp'`, `mac_source = 'arp_router'`, b, a},
	} {
		t.Run(tc.group+"/"+tc.name, func(t *testing.T) {
			for _, address := range []struct{ name, target string }{
				{"address kept", mergeRoleUp}, {"address adopted", mergeRoleStale},
				{"target vacated", mergeRoleVacated},
			} {
				t.Run(address.name, func(t *testing.T) {
					f.mergeDirections(t, tc.a, tc.b, func(t *testing.T, m mergePair) {
						f.set(m.target, address.target)
						f.set(m.source, mergeRoleUp)
						columns := groups[tc.group]
						want := make(map[string]any)
						side := into(m, tc.intoA, tc.intoB)
						followsAddress := tc.group == "MAC" || tc.group == "vendor" || tc.group == "detected OS"
						if address.target != mergeRoleUp && followsAddress {
							side = into(m, tc.intoB, tc.intoA)
						}
						switch side {
						case a:
							want = f.row(t, m.a, columns...)
						case b:
							want = f.row(t, m.b, columns...)
						default:
							for _, column := range columns {
								want[column] = nil
							}
						}
						f.merge(t, m.target, m.source)
						assert.Equal(t, want, f.row(t, m.target, columns...))
					})
				})
			}
		})
	}
}

func TestMergeHosts_Notes(t *testing.T) {
	f := newMergeFixture(t)
	for _, tc := range []struct {
		name, a, b   string
		intoA, intoB any
	}{
		{"both", `'A'`, `'B'`, "A\n\nB", "B\n\nA"},
		{"equal", `'A'`, `'A'`, "A", "A"},
		{"differ in white space", `'A'`, `'A '`, "A\n\nA ", "A \n\nA"},
		{"one", `'A'`, `NULL`, "A", "A"},
		{"one empty", `'A'`, `''`, "A", "A"},
		{"none", `NULL`, `NULL`, nil, nil},
		// The source's is taken as it is when the target has none.
		{"empty and missing", `''`, `NULL`, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mergeDirections(t, `notes = `+tc.a, `notes = `+tc.b, func(t *testing.T, m mergePair) {
				f.merge(t, m.target, m.source)
				assert.Equal(t, into(m, tc.intoA, tc.intoB), f.row(t, m.target)["notes"])
			})
		})
	}
}

// mergedAddress is where a merge leaves the host, and what it records about the
// addresses of the two records.
type mergedAddress struct {
	IP      string
	Vacated bool
	VIP     bool
	MAC     string
	Known   []string // former MACs
	Current []string // history rows marked current
	Past    []string // the other history rows
	Retired []string // addresses the merge retires for identity evidence
}

func (f *mergeFixture) address(t *testing.T, id uuid.UUID) mergedAddress {
	t.Helper()
	var got mergedAddress
	require.NoError(t, f.db.QueryRowContext(f.ctx, `
		SELECT host(ip_address), ip_vacated, is_vip, COALESCE(right(mac_address::text, 2), '')
		FROM hosts WHERE id = $1`, id).Scan(&got.IP, &got.Vacated, &got.VIP, &got.MAC))
	got.Known = f.texts(t, `SELECT right(mac_address::text, 2) FROM host_known_macs
		WHERE host_id = $1 ORDER BY mac_address`, id)
	const history = `SELECT host(ip_address) FROM host_ip_history
		WHERE host_id = $1 AND is_current = $2 ORDER BY ip_address`
	got.Current, got.Past = f.texts(t, history, id, true), f.texts(t, history, id, false)
	got.Retired = f.texts(t, `SELECT host(address) FROM identity_observations
		WHERE host_id = $1 AND state = 'retired' ORDER BY observed_at`, id)
	return got
}

// Record a has the MAC a1 and formerly a2, record b has b1 and b2.
func TestMergeHosts_AddressOutcome(t *testing.T) {
	const (
		ipA, ipB = mergeIPA, mergeIPB
		up       = `status = 'up', last_seen = '2026-03-01T12:00:00Z'`
		gone     = `status = 'gone', last_seen = '2026-03-01T09:00:00Z'`
		vacated  = gone + `, ip_vacated = TRUE`
		vip      = `, is_vip = TRUE, vip_reason = 'pair'`
	)
	f := newMergeFixture(t)
	all, none := []string{"a1", "a2", "b1", "b2"}, []string{}
	for _, tc := range []struct {
		name, a, b   string
		intoA, intoB mergedAddress
	}{
		{"both up", up, up,
			mergedAddress{ipA, false, false, "a1", all, []string{ipA}, []string{ipB}, []string{ipB}},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}}},
		{"one stale", gone, up,
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}}},
		{"both gone", gone, `status = 'gone', last_seen = '2026-03-01T12:00:00Z'`,
			mergedAddress{ipA, false, false, "a1", all, []string{ipA}, []string{ipB}, []string{ipB}},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}}},
		// An address left earlier was retired then.
		{"one vacated", vacated, up,
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, none},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, none}},
		// The status and the times of the source do not matter then.
		{"one vacated, the other older and gone", vacated, `status = 'gone', last_seen = '2026-02-01T00:00:00Z'`,
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, none},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, []string{ipA}, none}},
		{"both vacated", vacated, vacated,
			mergedAddress{ipA, true, false, "a1", all, none, []string{ipA, ipB}, none},
			mergedAddress{ipB, true, false, "b1", all, none, []string{ipA, ipB}, none}},
		{"same address reused", vacated + `, ip_address = '` + ipB + `'`, up,
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, none, none},
			mergedAddress{ipB, false, false, "b1", all, []string{ipB}, none, none}},

		{"one floating, both up", up + vip, up,
			mergedAddress{ipA, false, true, "a1", all, []string{ipA}, []string{ipB}, []string{ipB}},
			mergedAddress{ipB, false, false, "b1", []string{"b1", "b2"}, []string{ipB}, []string{ipA}, []string{ipA}}},
		// An ordinary host does not take the MACs of backing nodes.
		{"one floating and vacated", vacated + vip, up,
			mergedAddress{ipB, false, false, "b1", []string{"b1", "b2"}, []string{ipB}, []string{ipA}, none},
			mergedAddress{ipB, false, false, "b1", []string{"b1", "b2"}, []string{ipB}, []string{ipA}, none}},
		{"one floating, the other stale", gone, up + vip,
			mergedAddress{ipB, false, true, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}},
			mergedAddress{ipB, false, true, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}}},
		{"both floating, one stale", gone + vip, up + vip,
			mergedAddress{ipB, false, true, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}},
			mergedAddress{ipB, false, true, "b1", all, []string{ipB}, []string{ipA}, []string{ipA}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mergeDirections(t, `mac_address = '02:00:00:00:00:a1'`, `mac_address = '02:00:00:00:00:b1'`,
				func(t *testing.T, m mergePair) {
					a, b := m.a, m.b
					// Past the trigger that retires an address a host leaves.
					f.exec(`ALTER TABLE hosts DISABLE TRIGGER identity_host`)
					f.set(a, tc.a)
					f.set(b, tc.b)
					f.exec(`ALTER TABLE hosts ENABLE TRIGGER identity_host`)
					f.exec(`INSERT INTO host_known_macs (host_id, mac_address)
						VALUES ($1, '02:00:00:00:00:a1'), ($1, '02:00:00:00:00:a2'),
						       ($2, '02:00:00:00:00:b1'), ($2, '02:00:00:00:00:b2')`, a, b)
					f.exec(`INSERT INTO host_ip_history (host_id, ip_address, is_current)
						SELECT id, ip_address, NOT ip_vacated FROM hosts WHERE id IN ($1, $2)`, a, b)

					f.merge(t, m.target, m.source)
					assert.Equal(t, into(m, tc.intoA, tc.intoB), f.address(t, m.target))
					// The release of the source's address leaves nothing behind.
					assert.Zero(t, f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1`, m.source))
				})
		})
	}
}

// Every row about either record stays, unchanged but for the host it is about.
func TestMergeHosts_PreservesHistory(t *testing.T) {
	f := newMergeFixture(t)
	tables := []string{"host_history", "host_status_events", "host_timeout_events", "host_dns_records",
		"alert_rules", "identity_observations", "port_scans", "host_scan_timings"}
	rows := func(t *testing.T, table string, ids ...uuid.UUID) []string {
		t.Helper()
		found := make([]string, 0, len(ids))
		for _, id := range ids {
			found = append(found, f.texts(t, `SELECT (to_jsonb(r) - 'host_id')::text FROM `+table+` r
				WHERE host_id = $1`, id)...)
		}
		return found
	}
	for name, role := range map[string]string{"address kept": mergeRoleUp, "address adopted": mergeRoleStale} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, "", "", func(t *testing.T, m mergePair) {
				target, source := m.target, m.source
				f.set(target, role)
				group := f.texts(t, `INSERT INTO host_groups (name) VALUES ('merge ' || uuid_generate_v4())
					RETURNING id::text`)[0]
				f.exec(`DELETE FROM host_status_events`)
				for i, id := range []uuid.UUID{target, source} {
					job := f.job("completed", i+2, "merge")
					f.port(job, id, 443, "open", "1")
					f.timing(job, id, 1000+i, 100)
					f.exec(`INSERT INTO host_history (host_id, job_id, event_type) VALUES ($1, $2, 'seen')`, id, job)
					f.exec(`INSERT INTO host_status_events (host_id, from_status, to_status, changed_at)
						VALUES ($1, 'down', 'up', now() - interval '3 days')`, id)
					f.exec(`INSERT INTO host_timeout_events (host_id, recorded_at)
						VALUES ($1, now() - interval '4 days')`, id)
					// The same record twice stays twice.
					f.exec(`INSERT INTO host_dns_records (host_id, record_type, value)
						VALUES ($1, 'PTR', 'both.example')`, id)
					f.exec(`INSERT INTO alert_rules (host_id, trigger, channel_url)
						SELECT $1, (enum_range(NULL::alert_trigger))[1], 'https://example.com/hook'`, id)
					f.exec(`INSERT INTO host_group_members (group_id, host_id) VALUES ($1, $2)`, group, id)
				}
				before := make(map[string][]string)
				for _, table := range tables {
					before[table] = rows(t, table, target, source)
					require.Len(t, before[table], 2, table)
				}

				f.merge(t, target, source)

				for _, table := range tables {
					assert.Subset(t, rows(t, table, target), before[table], table)
					assert.Empty(t, rows(t, table, source), table)
				}
				for _, table := range []string{"host_history", "host_timeout_events", "host_dns_records",
					"alert_rules", "port_scans", "host_scan_timings"} {
					assert.Len(t, rows(t, table, target), 2, table)
				}
				assert.Equal(t, 1, f.count(`SELECT count(*) FROM host_group_members WHERE host_id = $1`, target))
			})
		})
	}
}

// What a merge does not carry over: it goes with the source.
func TestMergeHosts_DropsSourceLinks(t *testing.T) {
	f := newMergeFixture(t)
	zone := f.texts(t, `INSERT INTO dns_zones (name, zone_name, provider) VALUES ('z', 'example', 'axfr')
		RETURNING id::text`)[0]
	other := f.record(t, "192.0.2.30", "")
	for name, role := range map[string]string{"address kept": mergeRoleUp, "address adopted": mergeRoleStale} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, "", "", func(t *testing.T, m mergePair) {
				target, source := m.target, m.source
				f.set(target, role)
				require.NoError(t, f.hosts.DismissHostDuplicate(f.ctx, source, other))
				f.exec(`DELETE FROM dns_zone_records`)
				f.exec(`INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip, host_id)
					SELECT $1, 'www.example', 'A', host(ip_address), ip_address, id
					FROM hosts WHERE id = $2`, zone, source)

				f.merge(t, target, source)

				assert.Zero(t, f.count(`SELECT count(*) FROM host_dismissed_duplicates`))
				// The next zone sync finds the owner of the address again.
				assert.Equal(t, 1, f.count(`SELECT count(*) FROM dns_zone_records WHERE host_id IS NULL`))
			})
		})
	}
}

// One record can be stored per port. The target's stays, whole, and says
// nothing about the source having had one too.
func TestMergeHosts_PortCollision(t *testing.T) {
	f := newMergeFixture(t)
	for _, address := range []struct{ name, role string }{
		{"address kept", mergeRoleUp}, {"address adopted", mergeRoleStale}, {"target vacated", mergeRoleVacated},
	} {
		t.Run(address.name, func(t *testing.T) {
			f.mergeDirections(t, "", "", func(t *testing.T, m mergePair) {
				target, source := m.target, m.source
				job := f.job("completed", 2, "both")
				for id, side := range map[uuid.UUID]string{target: "target", source: "source"} {
					own := map[string]int{"target": 8001, "source": 8002}[side]
					// The source's is the newer one, which does not matter.
					age := map[string]string{"target": "5 hours", "source": "1 hour"}[side]
					f.exec(`INSERT INTO certificates (host_id, port, subject_cn, scanned_at)
						SELECT $1, p, $2, now() - $3::interval FROM unnest(ARRAY[443, $4::int]) p`, id, side, age, own)
					f.exec(`INSERT INTO port_banners (host_id, port, protocol, service, scanned_at)
						VALUES ($1, 443, 'tcp', $2, now() - $3::interval), ($1, $4, 'tcp', $2, now()),
						       ($1, 53, CASE $2 WHEN 'target' THEN 'tcp' ELSE 'udp' END, $2, now())`,
						id, side, age, own)
					f.exec(`INSERT INTO host_snmp_data (host_id, sys_name, collected_at)
						VALUES ($1, $2, now() - $3::interval)`, id, side, age)
					f.port(job, id, 443, "open", side)
					f.port(job, id, own, "open", side)
					f.timing(job, id, map[string]int{"target": 100, "source": 200}[side], 10)
				}
				f.set(target, address.role) // a vacated host records no scans

				f.merge(t, target, source)

				assert.Equal(t, []string{"443 target", "8001 target", "8002 source"}, f.texts(t, `
					SELECT port || ' ' || subject_cn FROM certificates WHERE host_id = $1 ORDER BY port`, target))
				assert.Equal(t, []string{"53/tcp target", "53/udp source", "443/tcp target", "8001/tcp target",
					"8002/tcp source"}, f.texts(t, `SELECT port || '/' || protocol || ' ' || service
					FROM port_banners WHERE host_id = $1 ORDER BY port, protocol`, target))
				assert.Equal(t, []string{"target"}, f.texts(t,
					`SELECT sys_name FROM host_snmp_data WHERE host_id = $1`, target))
				assert.Equal(t, []string{"443 target", "8001 target", "8002 source"}, f.texts(t, `
					SELECT port || ' ' || service_version FROM port_scans WHERE host_id = $1 ORDER BY port`, target))
				assert.Equal(t, []string{"100"}, f.texts(t,
					`SELECT duration_ms::text FROM host_scan_timings WHERE host_id = $1`, target))
				// Product evidence is kept from both, with its own address.
				assert.Equal(t, 4, f.count(`SELECT count(*) FROM identity_observations
					WHERE host_id = $1 AND source = 'port-scan'`, target))
			})
		})
	}
}

// The tests below hold outcomes that look wrong. A change to one of them
// belongs to #2160.

// The certificate at the address the merged host has is dropped for one from the
// address it left. That one no longer counts (#2156), so none does.
func TestMergeHosts_KnownCertificateOfLeftAddress(t *testing.T) {
	f := newMergeFixture(t)
	identities := NewIdentityRepository(f.db)
	issuers := func(t *testing.T, id uuid.UUID) []string {
		t.Helper()
		page, err := identities.HostProducts(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		return page[id].CertIssuers
	}
	target, source := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, "")
	// Vacated long before either certificate was read.
	f.exec(`UPDATE hosts SET ip_vacated = TRUE, status = 'gone' WHERE id = $1`, target)
	f.exec(`UPDATE identity_observations SET observed_at = now() - interval '9 days' WHERE host_id = $1`, target)
	f.exec(`INSERT INTO certificates (host_id, port, subject_cn, issuer, scanned_at, origin)
		VALUES ($1, 443, 'left', 'Left Address', now() - interval '2 hours',
		        ROW($3::inet, NULL, now(), address_period($3::inet))::evidence_origin),
		       ($2, 443, 'printer', 'HP Inc', now() - interval '1 hour',
		        ROW($4::inet, NULL, now(), address_period($4::inet))::evidence_origin)`,
		target, source, mergeIPA, mergeIPB)
	require.Equal(t, []string{"HP Inc"}, issuers(t, source))

	f.merge(t, target, source)

	assert.Equal(t, mergeIPB, f.address(t, target).IP)
	assert.Empty(t, issuers(t, target))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM certificates WHERE host_id = $1 AND subject_cn = 'left'`, target))
	assert.Zero(t, f.count(`SELECT count(*) FROM certificates WHERE subject_cn = 'printer'`))
}

// Retiring one address leaves a certificate read at the address the host still has
// (#2156). Merging a duplicate retires one in each direction.
func TestMergeHosts_RetirementKeepsCertificate(t *testing.T) {
	f := newMergeFixture(t)
	identities := NewIdentityRepository(f.db)
	evidence := func(t *testing.T, id uuid.UUID) HostProducts {
		t.Helper()
		page, err := identities.HostProducts(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		return page[id]
	}
	for name, printerIsTarget := range map[string]bool{"address kept": true, "address adopted": false} {
		t.Run(name, func(t *testing.T) {
			printer, duplicate := f.record(t, mergeIPA, mergeRoleUp), f.record(t, mergeIPB, mergeRoleStale)
			f.exec(`INSERT INTO certificates (host_id, port, subject_cn, sans, issuer, scanned_at, origin)
				VALUES ($1, 443, 'printer', '{printer.example}', 'HP Inc', now() - interval '1 hour',
				        ROW($2::inet, NULL, now(), address_period($2::inet))::evidence_origin)`, printer, mergeIPA)
			require.Equal(t, []string{"HP Inc"}, evidence(t, printer).CertIssuers)
			require.Len(t, evidence(t, printer).PlatformCertificates, 1)

			target, source := printer, duplicate
			if !printerIsTarget {
				target, source = duplicate, printer
			}
			t.Cleanup(func() { f.exec(`DELETE FROM hosts WHERE id = $1`, target) })
			f.merge(t, target, source)

			got := f.address(t, target)
			require.Equal(t, mergeIPA, got.IP, "the printer's address survives")
			require.Equal(t, []string{mergeIPB}, got.Retired)
			assert.Equal(t, 1, f.count(`SELECT count(*) FROM certificates WHERE host_id = $1`, target))
			assert.Equal(t, []string{"HP Inc"}, evidence(t, target).CertIssuers)
			assert.Len(t, evidence(t, target).PlatformCertificates, 1)
		})
	}
}

// Seeing the MAC on either record after the conflict resolves it.
func TestMergeHosts_ConflictOverFormerMAC(t *testing.T) {
	f := newMergeFixture(t)
	f.mergeDirections(t, mergeRoleUp+`, mac_address='02:00:00:00:00:a1'`,
		mergeRoleStale+`, mac_address='02:00:00:00:00:b1'`, func(t *testing.T, m mergePair) {
			f.exec(`INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
			SELECT id, mac_address, first_seen, last_seen FROM hosts`)
			f.exec(`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, '02:00:00:00:00:b2')`, m.b)
			f.certificate(m.a, mergeIPA, "printer.example", "HP Inc")
			f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac, first_seen, last_seen)
			SELECT h, m::macaddr, now()-interval '11 hours', now()-interval '10 hours' FROM unnest($1::uuid[]) h,
			unnest(ARRAY['02:00:00:00:00:b1', '02:00:00:00:00:b2']) m`, pq.Array([]uuid.UUID{m.a, m.b}))
			require.Empty(t, f.evidence(m.a).Certificates)
			f.merge(t, m.target, m.source)
			assert.Zero(t, f.count(`SELECT count(*) FROM host_mac_conflicts`))
			assert.Equal(t, []string{"a1", "b1", "b2"}, f.address(t, m.target).Known)
			assert.Equal(t, []string{"HP Inc"}, f.products(m.target).CertIssuers)
			assert.Zero(t, f.count(`SELECT count(*) FROM host_known_macs
			WHERE mac_address <> '02:00:00:00:00:b2' AND last_seen > now() - interval '59 minutes'`))
		})
}

func TestMergeHosts_UnresolvedMAC(t *testing.T) {
	f := newMergeFixture(t)
	for _, name := range []string{"another holder", "later conflict"} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
				const former = "02:00:00:00:00:b2"
				f.exec(`INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
					VALUES ($1,$2,now()-interval '3 hours',now()-interval '1 hour')`, m.b, former)
				age := 0
				if name == "another holder" {
					id := f.record(t, "192.0.2.30", "mac_address='"+former+"'")
					t.Cleanup(func() { f.exec(`DELETE FROM hosts WHERE id=$1`, id) })
					age = 2
				}
				f.exec(`INSERT INTO host_mac_conflicts (host_id,reported_mac,first_seen,last_seen)
					VALUES ($1,$2,now()-interval '3 hours',now()-make_interval(hours=>$3))`, m.a, former, age)
				f.merge(t, m.target, m.source)
				assert.Equal(t, []string{former}, f.texts(t, `SELECT reported_mac::text FROM host_mac_conflicts
					WHERE host_id=$1`, m.target))
			})
		})
	}
}

func TestMergeHosts_ConflictOverCurrentMAC(t *testing.T) {
	f := newMergeFixture(t)
	const active = mergeRoleUp + ", mac_address='02:00:00:00:00:a1'"
	const old = "status='gone', last_seen=now()-interval '1 day', mac_address='02:00:00:00:00:b1'"
	for _, name := range []string{"pair alone", "third holder"} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, active, old, func(t *testing.T, m mergePair) {
				if name == "third holder" {
					id := f.record(t, "192.0.2.30", "mac_address='02:00:00:00:00:b1'")
					t.Cleanup(func() { f.exec(`DELETE FROM hosts WHERE id=$1`, id) })
				}
				f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac)
					VALUES ($1, '02:00:00:00:00:b1')`, m.a)
				f.merge(t, m.target, m.source)
				held, err := f.hosts.HeldByMACConflict(f.ctx, m.target)
				require.NoError(t, err)
				assert.Equal(t, name == "third holder", held)
			})
		})
	}
}
