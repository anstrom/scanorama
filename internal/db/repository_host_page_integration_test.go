//go:build integration

package db

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestPendingMACConflicts(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)
	a, b := f.host("192.0.2.1"), f.host("192.0.2.2")
	f.host("192.0.2.3")
	f.exec(`INSERT INTO host_mac_conflicts(host_id, reported_mac) VALUES
		($1, '02:00:00:00:01:01'), ($1, '02:00:00:00:01:02'), ($2, '02:00:00:00:02:01')`, a, b)
	f.exec(`UPDATE hosts SET ignore_scanning = true WHERE id = $1`, b)
	reports, hosts, err := NewStatsRepository(f.db).MACConflictCounts(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 3, reports)
	require.Equal(t, 2, hosts)
	pending := true
	filter := &HostFilters{PendingMAC: &pending, SortBy: "ip_address", SortOrder: "asc"}
	for offset, id := range []uuid.UUID{a, b} {
		page, total, err := repo.ListHosts(f.ctx, filter, offset, 1)
		require.NoError(t, err)
		require.EqualValues(t, hosts, total)
		require.Len(t, page, 1)
		require.Equal(t, id, page[0].ID)
		require.Equal(t, 2-offset, page[0].PendingMACConflicts)
	}
	paused := true
	filter.IgnoreScanning = &paused
	page, total, err := repo.ListHosts(f.ctx, filter, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, b, page[0].ID)
	pending = false
	page, total, err = repo.ListHosts(f.ctx, filter, 0, 1)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, page)
}

func TestListHostsPageMatchesUnpaginatedQuery(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)
	filters := seedHostPage(t, f)
	repo := NewHostRepository(f.db)
	t.Run("unique across pages", func(t *testing.T) {
		checkHostPageUniqueness(t, f, repo)
	})
	read, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer read.Close()
	ctx := read.Context(f.ctx)
	sorts := append([]string{"", "unrecognized"}, slices.Sorted(maps.Keys(validHostSortColumns))...)
	const pageSize = 2
	for _, sortBy := range sorts {
		for _, direction := range []string{"asc", "desc"} {
			for name, filter := range filters {
				t.Run(sortBy+"/"+direction+"/"+name, func(t *testing.T) {
					filter.SortBy, filter.SortOrder = sortBy, direction
					want, count := listHostsBeforePaging(t, ctx, repo, &filter)
					require.Len(t, want, int(count))
					for offset := 0; offset < len(want); offset += pageSize {
						got, total, err := repo.ListHosts(ctx, &filter, offset, pageSize)
						require.NoError(t, err)
						require.Equal(t, count, total)
						require.Equal(t, want[offset:min(offset+pageSize, len(want))], got)
					}
					got, total, err := repo.ListHosts(ctx, &filter, len(want), pageSize)
					require.NoError(t, err)
					require.Equal(t, count, total)
					require.Empty(t, got)
				})
			}
		}
	}
}

// listHostsBeforePaging uses the former list and count queries, reading the
// full ordered result so page boundaries can be checked independently.
func listHostsBeforePaging(
	t *testing.T, ctx context.Context, repo *HostRepository, filters *HostFilters,
) (hosts []*Host, total int64) {
	t.Helper()
	where, args, none, err := repo.hostListWhere(ctx, filters)
	require.NoError(t, err)
	if none {
		return nil, 0
	}

	require.NoError(t, repo.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT h.id) FROM hosts h
		LEFT JOIN port_scans ps ON h.id = ps.host_id `+where, args...).Scan(&total))

	column := validHostSortColumns[filters.SortBy]
	if column == "" {
		column = "h.last_seen"
	}
	order, nulls := " DESC NULLS ", "LAST"
	if filters.SortOrder == "asc" {
		order = " ASC NULLS "
		if filters.SortBy == sortColLastPortScan {
			nulls = "FIRST"
		}
	}
	if filters.SortBy != sortColHostID {
		nulls += ", h.id"
	}
	window, params := repo.db.evidenceWindow(InventoryTime(ctx)), &sqlArgs{values: args}
	query := listHostsBaseQuery(params.add(window.since), params.add(window.until)) +
		" " + where + " ORDER BY " + column + order + nulls
	query, err = repo.db.bindScore(ctx, query, params, false)
	require.NoError(t, err)
	rows, err := repo.db.QueryContext(ctx, query, params.values...)
	require.NoError(t, err)
	defer closeRows(rows)
	hosts, err = repo.scanHostRows(rows)
	require.NoError(t, err)
	require.NoError(t, attachNames(ctx, repo.db, hosts, repo.db.evidenceWindow(InventoryTime(ctx))))
	require.NoError(t, InventoryFrom(ctx).applyScores(ctx, hosts, false))
	return hosts, total
}

func seedHostPage(t *testing.T, f *retentionFixture) map[string]HostFilters {
	t.Helper()
	timed, closed, retained := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3")
	plain, paused := f.host("192.0.2.4"), f.host("192.0.2.5")
	outside := f.host("198.51.100.1")
	older, latest := f.job("completed", 48, ""), f.job("completed", 24, "")
	tied := f.job("completed", 24, "")
	f.exec(`UPDATE scan_jobs dst
		SET created_at = src.created_at, started_at = src.started_at, completed_at = src.completed_at
		FROM scan_jobs src WHERE src.id = $1 AND dst.id = $2`, latest, tied)
	failed := f.job("failed", 12, "")
	f.port(older, timed, 80, "open", "")
	f.port(latest, timed, 80, "open", "")
	f.port(latest, timed, 443, "open", "")
	f.port(older, closed, 80, "open", "")
	f.port(latest, closed, 80, "closed", "")
	f.port(failed, outside, 443, "open", "")
	// Give timed multiple completed timings (including equal completed_at) plus a
	// retained timing so both branches of latest_host_scan_timing produce rows for it.
	f.timing(older, timed, 20000, 100)
	f.timing(latest, timed, 12000, 100)
	f.timing(tied, timed, 12000, 100)
	f.timing(latest, closed, 15000, 250)
	f.exec(`INSERT INTO retained_host_history
		(host_id, timing_job_id, timing_completed_at, duration_ms, port_count) VALUES
		($1, gen_random_uuid(), NOW() - INTERVAL '72 hours', 30000, 100),
		($2, gen_random_uuid(), NOW() - INTERVAL '36 hours', 12000, 100)`, timed, retained)
	f.exec(`INSERT INTO retained_port_states (host_id, port, protocol, id, state, scanned_at)
		VALUES ($1, 80, 'tcp', gen_random_uuid(), 'open', NOW() - INTERVAL '3 days')`, retained)
	f.exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES
		($1, 'PTR', 'other.example.test'), ($1, 'PTR', 'alias.example.test')`, closed)
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '4 days', last_seen = NOW() - INTERVAL '1 day'`)
	f.exec(`UPDATE hosts SET last_seen = NOW(), status = 'down' WHERE id = $1`, outside)
	_, err := NewHostRepository(f.db).BulkSetOS(t.Context(), []uuid.UUID{timed, retained}, &ManualOS{Family: "Linux"})
	require.NoError(t, err)
	f.exec(`UPDATE hosts SET hostname = 'node.example.test',
		vendor = 'Vendor', device_type = 'router', device_type_confidence = 60, device_type_source = 'inferred',
		response_time_ms = 1, response_time_avg_ms = 3,
		last_port_scan_at = NOW() - INTERVAL '1 day', tags = ARRAY['edge'] WHERE id = ANY($1::uuid[])`,
		pq.Array([]uuid.UUID{timed, retained}))
	f.exec(`UPDATE hosts SET ignore_scanning = true, exclude_scheduled_scans = true WHERE id = $1`, paused)
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, plain)

	expr := func(raw string) *FilterExpr {
		t.Helper()
		filter, err := ParseFilterExpr([]byte(raw))
		require.NoError(t, err)
		return filter
	}
	group := uuid.New()
	f.exec(`INSERT INTO host_groups (id, name) VALUES ($1, 'page group')`, group)
	f.exec(`INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2), ($3, $2)`, timed, group, retained)
	confidence, active := 70, false
	return map[string]HostFilters{
		"all":      {},
		"search":   {Search: "example"},
		"combined": {Network: "192.0.2.0/24", Status: "up", ExcludeIDs: []uuid.UUID{timed}},
		"device": {
			DeviceType: "router", DeviceTypeSource: DeviceTypeSourceInferred, MaxConfidence: &confidence,
		},
		"os/vendor":       {OSFamily: "Linux", Vendor: "endor"},
		"active":          {IgnoreScanning: &active, ScheduledScan: true, ExcludeVacated: true, ExcludeSlow: true},
		"slow":            {SlowTargets: []string{"192.0.2.0/24"}},
		"no-slow-targets": {SlowTargets: []string{"203.0.113.0/24"}},
		"no-match":        {Search: "no-match"},
		"open-port":       {Expr: expr(`{"field":"open_port","cmp":"is","value":"80"}`)},
		"scan-count":      {Expr: expr(`{"field":"scan_count","cmp":"gt","value":"0"}`)},
		"group":           {Expr: expr(`{"field":"group","cmp":"is","value":"` + group.String() + `"}`)},
		"missing-name": {
			Expr: expr(`{"field":"missing","cmp":"is","value":"name"}`).WithNameless([]uuid.UUID{plain, paused}),
		},
		"missing-services": {Expr: expr(`{"field":"missing","cmp":"is","value":"services"}`)},
		"slow-scan-tag":    {Expr: expr(`{"field":"tags","cmp":"contains","value":"slow-scan"}`)},
		"or": {Expr: expr(`{"op":"OR","conditions":[{"field":"open_port","cmp":"is_not","value":"80"},
			{"field":"tags","cmp":"contains","value":"edge"}]}`)},
	}
}

// The only join in the page selector is to latest_host_scan_timing.
// Multiple live and retained timings must still yield one row per host.
func checkHostPageUniqueness(t *testing.T, f *retentionFixture, repo *HostRepository) {
	t.Helper()
	require.Equal(t, 0, f.count(`SELECT COUNT(*) - COUNT(DISTINCT host_id) FROM latest_host_scan_timing`),
		"latest_host_scan_timing must emit at most one row per host")
	require.Equal(t, 3, f.count(`SELECT COUNT(*) FROM latest_host_scan_timing`),
		"expected one latest timing row for each of the three timed hosts")

	totalHosts := int64(f.count(`SELECT COUNT(*) FROM hosts`))
	sorts := []string{"", sortColScanDuration, sortColScanRate, sortColOpenPorts, filterFieldScanCount}
	for _, sortBy := range sorts {
		for _, direction := range []string{"asc", "desc"} {
			t.Run(sortBy+"/"+direction, func(t *testing.T) {
				seen := make(map[uuid.UUID]struct{}, totalHosts)
				filter := HostFilters{SortBy: sortBy, SortOrder: direction}
				for offset := 0; offset < int(totalHosts); offset++ {
					page, total, err := repo.ListHosts(f.ctx, &filter, offset, 1)
					require.NoError(t, err)
					require.Equal(t, totalHosts, total)
					require.Len(t, page, 1)
					_, dup := seen[page[0].ID]
					require.False(t, dup, "host %s returned more than once", page[0].ID)
					seen[page[0].ID] = struct{}{}
				}
				require.Len(t, seen, int(totalHosts))
			})
		}
	}
}
