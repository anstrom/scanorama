//go:build integration

package db

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The host list, its count, the IDs a bulk change takes and the group member
// list must find the same hosts by every name a host can be shown under.
func TestHostSearch_FindsEveryNameShown(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	setName := func(column string) func(uuid.UUID, string) {
		return func(id uuid.UUID, name string) {
			exec(`UPDATE hosts SET `+column+` = $2 WHERE id = $1`, id, name)
		}
	}
	custom, hostname, mdns := setName("custom_name"), setName("hostname"), setName("mdns_name")
	snmp := func(id uuid.UUID, name string) {
		exec(`INSERT INTO host_snmp_data (host_id, sys_name) VALUES ($1, $2)`, id, name)
	}
	ptr := func(id uuid.UUID, name string) {
		exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, id, name)
	}

	hosts := make(map[string]uuid.UUID)
	add := func(key, ip string) uuid.UUID {
		hosts[key] = insertActivityTestHost(ctx, t, database, ip)
		return hosts[key]
	}
	custom(add("custom", "127.10.45.1"), "\u00a0 Front desk\t")
	hostname(add("hostname", "127.10.45.2"), "stored.example.test")
	mdns(add("mdns", "127.10.45.3"), " Printer-Hall.LOCAL ")
	mdns(add("mdns domain", "127.10.45.4"), "dc1.corp.local")
	mdns(add("mdns unusable", "127.10.45.5"), "multicast.example.test")
	snmp(add("snmp", "127.10.45.6"), "  core-switch ")
	snmp(add("snmp unusable", "127.10.45.7"), "bad\u0001switch")
	snmp(add("snmp too long", "127.10.45.8"), "longswitch"+strings.Repeat("x", 244))
	ptr(add("ptr", "127.10.45.9"), "reverse.example.test")
	exec(`INSERT INTO certificates (host_id, port, subject_cn, sans, dns_names) VALUES
		($1, 443, 'unverified.example.test', '{www.verified.example.test,unverified.example.test}', $2),
		($1, 8443, 'unverified.example.test', '{}', '{}')`,
		add("cert", "127.10.45.10"), pq.Array([]string{"verified.example.test", "www.verified.example.test"}))
	// Several names of one host match; it is still one host.
	all := add("all", "127.10.45.11")
	custom(all, "many")
	hostname(all, "many.example.test")
	mdns(all, "many.local")
	snmp(all, "many")
	ptr(all, "many-1.example.test")
	ptr(all, "many-2.example.test")
	// The zone names the address, by a record and by an alias.
	add("zone", "127.10.45.12")
	var zone uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx, `
		INSERT INTO dns_zones (name, zone_name, provider) VALUES ($1, 'zone.test', 'axfr') RETURNING id`,
		"search-"+uuid.NewString()).Scan(&zone))
	t.Cleanup(func() { exec(`DELETE FROM dns_zones WHERE id = $1`, zone) })
	exec(`INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip) VALUES
		($1, 'node.zone.test', 'A', '127.10.45.12', '127.10.45.12'),
		($1, 'alias.zone.test', 'CNAME', 'node.zone.test', '127.10.45.12')`, zone)
	add("nameless", "127.10.45.13")

	hostRepo, groupRepo := NewHostRepository(database), NewGroupRepository(database)
	group, err := groupRepo.CreateGroup(ctx, CreateGroupInput{Name: "search-" + uuid.NewString()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, groupRepo.DeleteGroup(ctx, group.ID)) })
	ids := make([]uuid.UUID, 0, len(hosts))
	for _, id := range hosts {
		ids = append(ids, id)
	}
	_, err = groupRepo.AddHostsToGroup(ctx, group.ID, ids)
	require.NoError(t, err)

	hostIDs := func(listed []*Host) []uuid.UUID {
		got := make([]uuid.UUID, 0, len(listed))
		for _, h := range listed {
			got = append(got, h.ID)
		}
		return got
	}
	for search, keys := range map[string][]string{
		"FRONT DESK":            {"custom"},
		"stored.example":        {"hostname"},
		"printer-hall":          {"mdns"},
		"dc1.corp.local":        {"mdns domain"},
		".local":                {"mdns domain"}, // printer-hall is shown without it
		"multicast":             {},
		"core-switch":           {"snmp"},
		"bad":                   {},
		"longswitch":            {},
		"reverse.example":       {"ptr"},
		"verified.example.test": {"cert"},
		"unverified":            {},
		"node.zone":             {"zone"},
		"alias.zone":            {"zone"},
		"many":                  {"all"},
		"%":                     {},
		"_":                     {},
		"\u00a0":                {},
		"127.10.45.13":          {"nameless"},
		"/32":                   {},
	} {
		t.Run(search, func(t *testing.T) {
			want := make([]uuid.UUID, 0, len(keys))
			for _, key := range keys {
				want = append(want, hosts[key])
			}
			filters := &HostFilters{Search: search, Network: "127.10.45.0/24"}

			listed, total, err := hostRepo.ListHosts(ctx, filters, 0, 50)
			require.NoError(t, err)
			assert.ElementsMatch(t, want, hostIDs(listed), "host list")
			assert.EqualValues(t, len(want), total, "host count")

			matching, err := hostRepo.ListHostIDs(ctx, filters, 50)
			require.NoError(t, err)
			assert.ElementsMatch(t, want, matching, "all matching")

			members, total, err := groupRepo.GetGroupMembers(ctx, group.ID, 0, 50, search)
			require.NoError(t, err)
			assert.ElementsMatch(t, want, hostIDs(members), "group members")
			assert.EqualValues(t, len(want), total, "group member count")
		})
	}
}
