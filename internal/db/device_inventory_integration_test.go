//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDeviceInventory(t *testing.T) {
	f := newMergeFixture(t)
	f.exec("INSERT INTO networks(name,cidr,discovery_method) VALUES ('Example','192.0.2.0/24','tcp')")
	a, b, c := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1")
	other := f.host("192.0.2.2")
	f.exec("UPDATE hosts SET status='gone',device_type='switch',device_type_source='manual' WHERE id=$1", a)
	f.exec("UPDATE hosts SET device_type='router',device_type_source='confirmed' WHERE id=$1", c)
	_, err := f.hosts.SetManualOS(f.ctx, a, &ManualOS{Family: "Linux"})
	require.NoError(t, err)
	_, err = f.hosts.SetManualOS(f.ctx, c, &ManualOS{Family: "Windows"})
	require.NoError(t, err)
	f.set(b, "mac_address='02:00:00:00:00:02',notes='sample note',tags='{sample}'")
	f.port(f.job("completed", 1, "sample"), c, 443, "open", "1")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b, c}))
	groupRepo := NewGroupRepository(f.db)
	group, err := groupRepo.CreateGroup(f.ctx, CreateGroupInput{Name: "Sample"})
	require.NoError(t, err)
	_, err = groupRepo.AddHostsToGroup(f.ctx, group.ID, []uuid.UUID{a, b, c})
	require.NoError(t, err)
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	for _, filters := range []HostFilters{
		{Network: "198.51.100.0/24"}, {Search: "203.0.113.1"}, {DeviceType: "router"},
		{OSFamily: "Windows"},
		{Expr: &FilterExpr{Field: "notes", Cmp: "contains", Value: "sample"}},
		{Expr: &FilterExpr{Field: "mac_address", Cmp: "is", Value: "02:00:00:00:00:02"}},
		{Expr: &FilterExpr{Field: "tags", Cmp: "contains", Value: "sample"}},
		{Expr: &FilterExpr{Field: "service", Cmp: "is", Value: "svc"}}} {
		rows, total, err := f.hosts.ListHosts(ctx, &filters, 0, 10)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, rows, 1)
		require.Len(t, rows[0].Device.Members, 3)
		require.Equal(t, "up", rows[0].Status)
		require.Equal(t, "router", *rows[0].DeviceType)
		require.Equal(t, 1, rows[0].OpenPorts)
		require.Equal(t, new("Windows"), rows[0].OSFamily)
		coverage, err := f.hosts.HostCoverage(ctx, &filters)
		require.NoError(t, err)
		require.Equal(t, 1, coverage.Total)
		require.Equal(t, 0, coverage.MissingDeviceType)
		require.Equal(t, 1, coverage.WithOpenPorts)
	}
	for _, filter := range []HostFilters{{DeviceType: "switch"}, {OSFamily: "Linux"}} {
		_, total, err := f.hosts.ListHosts(ctx, &filter, 0, 10)
		require.NoError(t, err)
		require.Zero(t, total)
	}
	mapped, err := f.hosts.ListAddressHosts(ctx)
	require.NoError(t, err)
	count, err := v.MapDevices(ctx, mapped)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	networks := NewNetworkRepository(f.db)
	list, err := networks.ListNetworks(ctx, NetworkFilters{SortBy: colHostCount})
	require.NoError(t, err)
	require.EqualValues(t, 2, list[0].HostCount)
	require.EqualValues(t, 2, list[0].ActiveHostCount)
	totals, err := networks.Stats(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, totals.TotalHosts)
	got, err := groupRepo.GetGroup(ctx, group.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.MemberCount)
	groupRows, n, err := groupRepo.GetGroupMembers(ctx, group.ID, 0, 10, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Len(t, groupRows[0].Device.Members, 3)
	selected, err := f.hosts.ListHostIDs(ctx, &HostFilters{Search: "192.0.2.1"}, 501)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{a, b, c}, selected)
	changes, err := f.hosts.ListHostChanges(ctx, time.Time{}, 1)
	require.NoError(t, err)
	require.Len(t, changes.Changes, 1)
	require.Equal(t, 2, changes.NewCount)
	require.Zero(t, changes.GoneCount)
	detail, err := f.hosts.GetHost(ctx, a)
	require.NoError(t, err)
	require.NoError(t, v.DeviceDetail(ctx, detail))
	require.Equal(t, a, detail.ID)
	require.Len(t, detail.Device.Members, 3)
	for _, address := range detail.Device.Members {
		if address.ID == c {
			require.Len(t, address.Ports, 1)
			require.EqualValues(t, 443, address.Ports[0].Port)
		} else {
			require.Empty(t, address.Ports)
		}
	}
	ids := make([]uuid.UUID, 0, 2)
	for page := range 2 {
		rows, total, err := f.hosts.ListHosts(ctx, &HostFilters{SortBy: "open_ports"}, page, 1)
		require.NoError(t, err)
		require.EqualValues(t, 2, total)
		require.EqualValues(t, 4, v.ListAddressCount(total))
		require.Len(t, rows, 1)
		ids = append(ids, rows[0].ID)
	}
	require.NotEqual(t, ids[0], ids[1])
	require.Contains(t, ids, other)
	stats := NewStatsRepository(f.db)
	statuses, err := stats.HostsByStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"up": 2}, statuses)
	types, err := stats.HostsByDeviceType(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []DeviceTypeCount{{"router", 1}, {"unknown", 1}}, types)
	rows, _, err := f.hosts.ListHosts(ctx, &HostFilters{AddressesOnly: true}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 4)
}

func TestDeviceIndependentRole(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1")
	f.set(a, "device_type='printer',device_type_source='inferred',device_type_confidence=3")
	f.set(b, `device_type='router',device_type_source='inferred',device_type_confidence=95,
 device_type_evidence='[{"signal":"os"}]'`)
	f.set(c, "device_type='switch',device_type_source='inferred',device_type_confidence=90")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b, c}))
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	counts, err := f.hosts.HostCoverage(ctx, &HostFilters{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.OSUndetermined)
	require.Equal(t, "undetermined", v.AddressIdentity(a).OS.Applicability)
	require.Equal(t, "undetermined", v.AddressIdentity(b).OS.Applicability)
	// A legacy role with no signals remains local to that address.
	require.Equal(t, "embedded", v.AddressIdentity(c).OS.Applicability)
}

func TestDeviceCoverageFollowsDisplayedRole(t *testing.T) {
	for _, printerFirst := range []bool{false, true} {
		f := newMergeFixture(t)
		printer, server := f.host("192.0.2.1"), f.host("198.51.100.1")
		if (printer.String() < server.String()) != printerFirst {
			printer, server = server, printer
		}
		f.set(printer, `device_type='printer',device_type_confidence=95,device_type_source='inferred',
   device_type_evidence='[{"signal":"port"}]'`)
		f.set(server, `device_type='server',device_type_confidence=50,device_type_source='inferred',
   device_type_evidence='[{"signal":"port"}]'`)
		job := f.job("completed", 1, "sample")
		for _, port := range []int{631, 9100} {
			f.port(job, printer, port, "open", "1")
		}
		for _, port := range []int{88, 389, 445} {
			f.port(job, server, port, "open", "1")
		}
		require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{printer, server}))
		v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
		require.NoError(t, err)
		ctx := v.Context(f.ctx)
		c, err := f.hosts.HostCoverage(ctx, &HostFilters{DeviceType: "printer"})
		require.NoError(t, err)
		require.Equal(t, 1, c.Total)
		require.Equal(t, "embedded", v.AddressIdentity(printer).OS.Applicability)
		require.Equal(t, "general", v.AddressIdentity(server).OS.Applicability)
		require.Zero(t, c.MissingOS)
		require.Zero(t, c.OSGeneral)
		require.Zero(t, c.OSUndetermined)
		v.Close()
	}
}

func TestDeviceListFlags(t *testing.T) {
	f := newMergeFixture(t)
	a, b, other := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1")
	if a.String() > b.String() {
		a, b = b, a
	}
	f.set(a, `first_seen=now()-interval '10 days',last_seen=now()-interval '9 days',
		device_type='printer',device_type_source='manual',vendor='Example'`)
	f.set(b, `ignore_scanning=true,exclude_scheduled_scans=true,
  last_port_scan_at=now(),mac_address='02:00:00:00:00:01'`)
	f.exec(`UPDATE hosts SET regular_port_scan=ROW(ip_address,mac_address,now(),address_period(ip_address)),
		regular_port_scan_no_open=true WHERE id=$1`, a)
	f.exec("INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,'02:00:00:00:00:02')", b)
	f.exec(`INSERT INTO host_scan_timings(job_id,host_id,duration_ms,port_count)
 VALUES($1,$2,12000,100)`, f.job("completed", 1, "sample"), b)
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b}))
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	cutoff := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	for name, filter := range map[string]HostFilters{
		"active": {IgnoreScanning: new(false)}, "no conflicts": {PendingMAC: new(false)},
		"scheduled": {ScheduledScan: true}, "exclude slow": {ExcludeSlow: true},
		"exclude id":    {ExcludeIDs: []uuid.UUID{b}},
		"missing MAC":   {Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "mac"}},
		"never scanned": {Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "ports"}},
		"old scan":      {Expr: &FilterExpr{Field: "port_scan_age_days", Cmp: "gt", Value: "7"}},
		"low score":     {Expr: &FilterExpr{Field: "knowledge_score", Cmp: "lt", Value: "25"}},
		"new":           {Expr: &FilterExpr{Field: "first_seen", Cmp: "gt", Value: cutoff}},
	} {
		t.Run(name, func(t *testing.T) {
			rows, total, err := f.hosts.ListHosts(ctx, &filter, 0, 10)
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Equal(t, other, rows[0].ID)
			ids, err := f.hosts.ListHostIDs(ctx, &filter, 501)
			require.NoError(t, err)
			require.Equal(t, []uuid.UUID{other}, ids)
			coverage, err := f.hosts.HostCoverage(ctx, &filter)
			require.NoError(t, err)
			require.Equal(t, 1, coverage.Total)
		})
	}
	for _, filter := range []HostFilters{
		{IgnoreScanning: new(true)}, {PendingMAC: new(true)},
		{SlowTargets: []string{"192.0.2.0/24", "198.51.100.0/24"}},
		{Expr: &FilterExpr{Field: "knowledge_score", Cmp: "gt", Value: "74"}},
	} {
		ids, err := f.hosts.ListHostIDs(ctx, &filter, 501)
		require.NoError(t, err)
		require.ElementsMatch(t, []uuid.UUID{a, b}, ids)
	}
	for _, expr := range []*FilterExpr{
		{Field: "last_seen", Cmp: "lt", Value: cutoff},
		{Field: "missing", Cmp: "is_not", Value: "name"}, // unresolved names fail closed
	} {
		selected, err := f.hosts.ListHostIDs(ctx, &HostFilters{Expr: expr}, 501)
		require.NoError(t, err)
		require.Empty(t, selected)
	}
	ids, err := f.hosts.ListHostIDs(ctx, &HostFilters{IgnoreScanning: new(false), AddressesOnly: true}, 501)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{a, other}, ids)
}

func TestDeviceFilterScope(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c, other := f.host("192.0.2.1"), f.host("198.51.100.1"), f.host("203.0.113.1"), f.host("192.0.2.2")
	f.set(b, "vendor='Sample',mac_address='02:00:00:00:00:02',notes='sample note',tags='{prod}'")
	f.port(f.job("completed", 1, "sample"), c, 443, "open", "1")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b, c}))
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	check := func(t *testing.T, filter HostFilters, want ...uuid.UUID) {
		t.Helper()
		require.NoError(t, validateFilterExpr(filter.Expr, 0))
		rows, total, err := f.hosts.ListHosts(ctx, &filter, 0, 10)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, rows, 1)
		require.EqualValues(t, len(want), v.ListAddressCount(total))
		require.ElementsMatch(t, want, v.groups.expand([]uuid.UUID{rows[0].ID}))
		ids, err := f.hosts.ListHostIDs(ctx, &filter, 501)
		require.NoError(t, err)
		require.ElementsMatch(t, want, ids)
		names, err := f.hosts.ListHostNames(ctx, &filter)
		require.NoError(t, err)
		require.Len(t, names, 1)
		require.Equal(t, rows[0].ID, names[0].ID)
		coverage, err := f.hosts.HostCoverage(ctx, &filter)
		require.NoError(t, err)
		require.Equal(t, 1, coverage.Total)
	}
	for field, value := range map[string]string{
		"tags": "prod", "notes": "sample note", "service": "svc", "open_port": "443", "vendor": "Sample",
		"mac_address": "02:00:00:00:00:02", "network": "203.0.113.0/24",
		"ip_address": "192.0.2.1", "host_id": a.String(),
	} {
		t.Run(field, func(t *testing.T) {
			leaf := FilterExpr{Field: field, Cmp: "is_not", Value: value}
			check(t, HostFilters{Expr: &leaf}, other)
			leaf.Cmp = "is"
			if field == "tags" {
				leaf.Cmp = "contains"
			}
			check(t, HostFilters{Expr: &leaf}, a, b, c)
		})
	}
	nested := &FilterExpr{Op: "AND", Conditions: []FilterExpr{
		{Field: "tags", Cmp: "contains", Value: "prod"},
		{Op: "OR", Conditions: []FilterExpr{
			{Field: "service", Cmp: "is", Value: "svc"},
			{Field: "notes", Cmp: "is_not", Value: "sample note"},
		}},
	}}
	check(t, HostFilters{Expr: nested, Search: "192.0.2.1", Network: "203.0.113.0/24", Vendor: "Sample"}, a, b, c)
}

func TestDeviceNetworkCounts(t *testing.T) {
	f := newMergeFixture(t)
	f.exec(`INSERT INTO networks(name,cidr) VALUES
 ('A','192.0.2.0/24'),('B','192.0.2.0/25'),('C','198.51.100.0/24')`)
	a, b, c := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("198.51.100.1")
	f.host("192.0.2.200")
	f.set(a, "status='down'")
	f.set(b, "status='down'")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b, c}))
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	repo := NewNetworkRepository(f.db)
	networks, err := repo.ListNetworks(ctx, NetworkFilters{SortBy: colHostCount})
	require.NoError(t, err)
	require.Len(t, networks, 3)
	for i, name := range []string{"B", "C", "A"} {
		require.Equal(t, name, networks[i].Name)
		require.Equal(t, []int{1, 1, 2}[i], networks[i].HostCount)
		require.Equal(t, networks[i].HostCount, networks[i].ActiveHostCount)
		n, err := repo.GetNetwork(ctx, networks[i].ID)
		require.NoError(t, err)
		require.Equal(t, networks[i], n)
	}
	stats, err := repo.Stats(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.TotalHosts)
	require.Equal(t, 2, stats.ActiveHosts)
}
