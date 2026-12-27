//go:build integration

package db

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostTimingMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })
	hostID := uuid.New()
	_, err = tx.ExecContext(ctx, `INSERT INTO hosts(id,ip_address) VALUES($1,'192.0.2.218')`, hostID)
	require.NoError(t, err)
	specs := []string{"1-80,50-100,80", "T:22,U:53", "", "99-1"}
	for _, spec := range specs {
		job := uuid.New()
		_, err = tx.ExecContext(ctx, `INSERT INTO scan_jobs(id,status,started_at,completed_at,execution_details)
            VALUES($1,'completed',now(),now(),jsonb_build_object('ports',$2::text))`, job, spec)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `INSERT INTO port_scans(job_id,host_id,port,state,scan_duration_ms)
            VALUES($1,$2,22,'open',20000),($1,$2,53,'closed',20000)`, job, hostID)
		require.NoError(t, err)
	}
	migration, err := migrationFiles.ReadFile("059_host_scan_timings.sql")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	var rows, known, count, total int
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(port_count),sum(port_count),sum(duration_ms)
        FROM host_scan_timings WHERE host_id=$1`, hostID).Scan(&rows, &known, &count, &total)
	require.NoError(t, err)
	assert.Equal(t, len(specs), rows)
	assert.Equal(t, 1, known)
	assert.Equal(t, 100, count)
	assert.Equal(t, 20000*len(specs), total)
}

func TestHostTimingHistory(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	hosts := NewHostRepository(database)
	jobs := NewScanJobRepository(database)
	id := uuid.New()
	const ip = "192.0.2.217"
	require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{
		ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: HostStatusUp,
	}))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id) })
	record := func(ms, ports int, status string) {
		job := uuid.New()
		_, err := database.ExecContext(ctx, `
INSERT INTO scan_jobs(id,status,started_at,completed_at) VALUES($1,$2,now(),clock_timestamp())`, job, status)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id=$1", job) })
		require.NoError(t, jobs.RecordHostTiming(ctx, job, id, ms, ports))
	}
	filter := &HostFilters{Network: ip, SortBy: "scan_ms_per_port",
		Expr: &FilterExpr{Field: "tags", Cmp: "contains", Value: "slow-scan"}}
	record(10000, 100, "completed")
	record(500, 100, "failed")
	scope := HostFilters{Network: ip, ExcludeSlow: true, ScheduledScan: true}
	_, err := database.ExecContext(ctx, "UPDATE hosts SET exclude_scheduled_scans=true WHERE id=$1", id)
	require.NoError(t, err)
	skips, err := hosts.BatchSkips(ctx, scope, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, []BatchSkip{{HostID: id}}, skips, "a host covered by both rules is skipped once")
	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_vacated=true WHERE id=$1", id)
	require.NoError(t, err)
	skips, err = hosts.BatchSkips(ctx, scope, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, []BatchSkip{{HostID: id, Vacated: true}}, skips, "a slow vacated host is skipped once")
	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_vacated=false WHERE id=$1", id)
	require.NoError(t, err)
	scope.Network = "198.51.100.0/24"
	skips, err = hosts.BatchSkips(ctx, scope, 0, nil)
	require.NoError(t, err)
	assert.Empty(t, skips)
	list, total, err := hosts.ListHosts(ctx, filter, 0, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, int64(1), total)
	assert.True(t, list[0].SlowScan)
	assert.Equal(t, 10000, *list[0].ScanDurationMs)
	history, _, err := hosts.GetHostScans(ctx, id, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, 100, *history[0].HostPortCount)
	for _, ports := range []int{101, 0} {
		record(10000, ports, "completed")
		h, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		assert.False(t, h.SlowScan)
	}
	record(9000, 1, "completed")
	require.NoError(t, hosts.AddHostTags(ctx, id, []string{"slow-scan"}))
	_, total, err = hosts.ListHosts(ctx, filter, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, total)
}

func TestSlowTargetIPs(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	id, job := uuid.New(), uuid.New()
	const ip = "192.0.2.215"
	_, err := database.ExecContext(ctx,
		"INSERT INTO hosts (id,ip_address,hostname) VALUES ($1,$2,'timed.test')", id, ip)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id) })
	_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs(id,status,started_at,completed_at)
        VALUES($1,'completed',now(),now())`, job)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id=$1", job) })
	require.NoError(t, NewScanJobRepository(database).RecordHostTiming(ctx, job, id, 12000, 100))
	for _, target := range []string{ip, "192.0.2.214/31", "TIMED.test."} {
		list, total, err := repo.ListHosts(ctx, &HostFilters{SlowTargets: []string{target}}, 0, 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, id, list[0].ID)
		assert.Equal(t, int64(1), total)
	}
	_, total, err := repo.ListHosts(ctx, &HostFilters{Network: ip, ExcludeSlow: true}, 0, 1)
	require.NoError(t, err)
	assert.Zero(t, total)
	ips, err := repo.SlowTargetIPs(ctx, []string{"192.0.2.214", "other.test"})
	require.NoError(t, err)
	assert.Empty(t, ips)
	exclusion, err := NewNetworkRepository(database).InsertExclusion(ctx, nil, ip+"/32", "test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = NewNetworkRepository(database).DeleteExclusion(ctx, exclusion.ID) })
	scope := []string{"192.0.2.214/31"}
	_, n, err := repo.ListHosts(ctx, &HostFilters{SlowTargets: scope}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, n, "a preview should hide addresses already excluded by network rules")
	snapshot, err := repo.SlowTargetIPs(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, []string{ip}, snapshot)
	for _, excluded := range [][]string{nil, snapshot} {
		scan, createErr := NewScanRepository(database).CreateScan(ctx, CreateScanInput{
			Name: "scope", ScanType: "connect", Ports: "22", Targets: scope,
			RunOptions: &ScanRunOptions{ExcludedIPs: excluded},
		})
		require.NoError(t, createErr)
		t.Cleanup(func() { _ = NewScanRepository(database).DeleteScan(ctx, scan.ID) })
		if len(excluded) > 0 {
			require.NoError(t, NewNetworkRepository(database).DeleteExclusion(ctx, exclusion.ID))
		}
		_, n, listErr := repo.ListHosts(ctx, &HostFilters{SlowScanID: &scan.ID}, 0, 5)
		require.NoError(t, listErr)
		assert.Equal(t, int64(1-len(excluded)), n)
	}
	history, count, err := repo.GetHostScans(ctx, id, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)
	require.Len(t, history, 2)
	for _, scan := range history {
		if scan.RunOptions != nil {
			assert.Empty(t, scan.RunOptions.ExcludedIPs)
		}
	}
}

// A service scan can be slow even on a fast host. It must not set or clear
// the flag, including when retention deletes the original job records.
func TestServiceScanTiming(t *testing.T) {
	t.Parallel()
	f := newRetentionFixture(t)
	migrator := applyMigrationsBefore(f.ctx, t, f.db, "095")
	fast, slow := f.host("192.0.2.1"), f.host("192.0.2.2")
	only, retained := f.host("192.0.2.3"), f.host("192.0.2.4")

	plain := f.job("completed", 60*day, "plain")
	f.exec(`UPDATE scan_jobs SET execution_details = '{"scan_type":"syn","run_options":{"service_detection":false}}'
		WHERE id = $1`, plain)
	f.timing(plain, fast, 2000, 100)
	f.timing(plain, slow, 10000, 100)
	service := f.job("completed", 50*day, "service detection")
	f.exec(`UPDATE scan_jobs SET execution_details = '{"scan_type":"syn","run_options":{"service_detection":true}}'
		WHERE id = $1`, service)
	f.timing(service, fast, 90000, 100)
	f.timing(service, slow, 1000, 100)
	f.timing(service, only, 90000, 100)
	// Earlier retention may have purged one host while others still use the job.
	f.exec(`INSERT INTO retained_host_history
		(host_id, first_job_id, timing_job_id, timing_completed_at, duration_ms, port_count)
		SELECT $1, id, id, completed_at, 90000, 100 FROM scan_jobs WHERE id = $2`, retained, service)
	require.NoError(t, migrator.Up(f.ctx))

	check := func() {
		t.Helper()
		inv := f.inventory()
		assert.Equal(t, []string{"192.0.2.2"}, inv.Slow)
		assert.Equal(t, []BatchSkip{{HostID: slow}}, inv.Skips)
		assert.False(t, inv.Hosts[fast].SlowScan)
		assert.Equal(t, intPtr(2000), inv.Hosts[fast].ScanDurationMs)
		assert.True(t, inv.Hosts[slow].SlowScan)
		assert.Equal(t, intPtr(10000), inv.Hosts[slow].ScanDurationMs)
		for _, id := range []uuid.UUID{only, retained} {
			assert.False(t, inv.Hosts[id].SlowScan)
			assert.Nil(t, inv.Hosts[id].ScanDurationMs)
			assert.False(t, inv.Timing[id].HasTiming)
		}
	}
	check()
	hosts := NewHostRepository(f.db)
	history, _, err := hosts.GetHostScans(f.ctx, fast, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, service, history[0].ID)
	assert.Equal(t, intPtr(90000), history[0].HostDurationMs)
	_, total, err := hosts.ListHosts(f.ctx, &HostFilters{SlowTargets: []string{"192.0.2.0/24"}}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	_, total, err = hosts.ListHosts(f.ctx, &HostFilters{Network: "192.0.2.3", ExcludeSlow: true}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total, "a host with only service scans remains eligible")
	for _, kind := range []string{"aggressive", "comprehensive"} {
		job := f.job("completed", 40*day, kind)
		f.exec(`UPDATE scan_jobs SET execution_details = jsonb_build_object('scan_type', $2::text) WHERE id = $1`,
			job, kind)
		f.timing(job, only, 60000, 100)
		check()
	}
	_, deleted := f.purge(RetentionLimits{MaxAgeDays: 30})
	require.Equal(t, 4, deleted)
	check()
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM retained_host_history WHERE first_job_id = $1`, service))
}
