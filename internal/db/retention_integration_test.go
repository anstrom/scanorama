//go:build integration

package db

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retentionFixture seeds scan history in a scratch database of its own.
type retentionFixture struct {
	t    *testing.T
	ctx  context.Context
	db   *DB
	repo *RetentionRepository
}

// newMigratedRetentionFixture starts from the current schema.
func newMigratedRetentionFixture(t *testing.T) *retentionFixture {
	t.Helper()
	database := newMigratedDatabase(t)
	return &retentionFixture{
		t: t, ctx: t.Context(), db: database, repo: NewRetentionRepository(database),
	}
}

func (f *retentionFixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.ctx, query, args...)
	require.NoError(f.t, err)
}

func (f *retentionFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.db.QueryRowContext(f.ctx, query, args...).Scan(&n))
	return n
}

func (f *retentionFixture) host(ip string) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.exec(`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')`, id, ip)
	return id
}

// job adds a scan that was created, and unless it is active ended, hours ago.
func (f *retentionFixture) job(status string, hours int, name string) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.exec(`
		INSERT INTO scan_jobs (id, status, created_at, started_at, completed_at, execution_details)
		SELECT $1, $2::text, at, CASE WHEN $2::text <> 'pending' THEN at END,
			CASE WHEN $2::text IN ('completed', 'failed') THEN at END, jsonb_build_object('name', $4::text)
		FROM (SELECT NOW() - make_interval(hours => $3::int) AS at) a`, id, status, hours, name)
	return id
}

// port stores an observation of a port at the time its scan started.
func (f *retentionFixture) port(job, host uuid.UUID, port int, state, version string) {
	f.t.Helper()
	f.exec(`
		INSERT INTO port_scans (job_id, host_id, port, state,
		    service_name, service_product, service_version, scanned_at)
		SELECT id, $2, $3, $4, 'svc', 'Product', $5, COALESCE(started_at, NOW()) FROM scan_jobs WHERE id = $1`,
		job, host, port, state, version)
	f.originOfPorts()
}

// originOfPorts makes the stored results of the hosts ones that the scan found at
// the time they have, as CreateBatch does.
func (f *retentionFixture) originOfPorts() {
	f.t.Helper()
	f.exec(`UPDATE port_scans s
		SET state = s.state,
		    origin = ROW(h.ip_address, h.mac_address, s.scanned_at, address_period(h.ip_address))::evidence_origin
		FROM hosts h WHERE h.id = s.host_id AND s.origin IS NULL`)
}

func (f *retentionFixture) timing(job, host uuid.UUID, ms, ports int) {
	f.t.Helper()
	require.NoError(f.t, NewScanJobRepository(f.db).RecordHostTiming(f.ctx, job, host, ms, ports))
}

// purge runs the repository the way the service does, until nothing is left.
func (f *retentionFixture) purge(limits RetentionLimits) (hostScans, jobs int) {
	f.t.Helper()
	limits.FullTCPCooldownDays = 30
	hosts, err := f.repo.ScannedHosts(f.ctx, uuid.Nil, 1000)
	require.NoError(f.t, err)
	for _, id := range hosts {
		for more := true; more; {
			var n int
			n, more, err = f.repo.PurgeHost(f.ctx, id, limits)
			require.NoError(f.t, err)
			hostScans += n
		}
	}
	jobs, _, err = f.repo.DeleteEmptiedJobs(f.ctx, limits)
	require.NoError(f.t, err)
	return hostScans, jobs
}

func (f *retentionFixture) jobExists(id uuid.UUID) bool {
	return f.count(`SELECT COUNT(*) FROM scan_jobs WHERE id = $1`, id) == 1
}

// hostScans counts the scans with results for a host.
func (f *retentionFixture) hostScans(id uuid.UUID) int {
	return f.count(`SELECT COUNT(*) FROM (SELECT job_id FROM port_scans WHERE host_id = $1
		UNION SELECT job_id FROM host_scan_timings WHERE host_id = $1) s`, id)
}

// inventory is what the application reports about the current state.
type inventory struct {
	Hosts      map[uuid.UUID]Host
	KnownPorts map[uuid.UUID][]KnownPort
	Timing     map[uuid.UUID]HostFullTCPTiming
	Slow       []string
	Skips      []BatchSkip
	PortCounts []PortHostCount
	Services   []ServiceGroup
	Tags       []string
}

// inventory reads the current state through the repositories. The number of
// scans of a host is history, not state, so it is left out.
func (f *retentionFixture) inventory() inventory {
	f.t.Helper()
	hosts, smart := NewHostRepository(f.db), NewSmartScanRepository(f.db)
	inv := inventory{
		Hosts:      map[uuid.UUID]Host{},
		KnownPorts: map[uuid.UUID][]KnownPort{},
		Timing:     map[uuid.UUID]HostFullTCPTiming{},
	}
	list, _, err := hosts.ListHosts(f.ctx, &HostFilters{}, 0, 1000)
	require.NoError(f.t, err)
	for _, listed := range list {
		host, err := hosts.GetHost(f.ctx, listed.ID)
		require.NoError(f.t, err)
		assert.Equal(f.t, host.OpenPorts, listed.OpenPorts, "list and detail agree")
		assert.Equal(f.t, host.ObservedPorts, listed.ObservedPorts, "list and detail agree")
		assert.Equal(f.t, host.SlowScan, listed.SlowScan, "list and detail agree")
		host.ScanCount = 0
		inv.Hosts[host.ID] = *host
		inv.KnownPorts[host.ID], err = NewPortScanRepository(f.db).KnownPorts(f.ctx, host.ID)
		require.NoError(f.t, err)
		inv.Timing[host.ID], err = smart.HostFullTCPTiming(f.ctx, host.ID)
		require.NoError(f.t, err)
	}
	inv.Slow, err = hosts.SlowTargetIPs(f.ctx, []string{"192.0.2.0/24"})
	require.NoError(f.t, err)
	inv.Skips, err = hosts.BatchSkips(f.ctx, HostFilters{ExcludeSlow: true}, 0, nil)
	require.NoError(f.t, err)
	inv.PortCounts, err = NewPortRepository(f.db).ListPortHostCounts(f.ctx)
	require.NoError(f.t, err)
	inv.Services, _, err = NewServiceInventoryRepository(f.db).ListServices(f.ctx, &ServiceListFilters{}, 0, 1000)
	require.NoError(f.t, err)
	inv.Tags, err = hosts.GetAllTags(f.ctx)
	require.NoError(f.t, err)
	return inv
}

const day = 24 // hours

// The first cleanup preserves inventory and a second pass is a no-op.
func TestRetentionPreservesInventory(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)

	slow, fast := f.host("192.0.2.1"), f.host("192.0.2.2")
	first := f.job("completed", 90*day, "")
	f.port(first, slow, 22, "open", "1.0")
	f.port(first, slow, 80, "open", "1.0")
	f.port(first, fast, 443, "open", "2.0")
	f.timing(first, slow, 20000, 100)
	f.timing(first, fast, 200, 100)
	second := f.job("completed", 60*day, "")
	f.port(second, slow, 80, "closed", "")
	unresolved := f.job("failed", 60*day, "")
	f.exec(`UPDATE settings SET value = '30' WHERE key = 'retention.auto_purge_days'`)

	days, err := NewSettingsRepository(f.db).GetIntSetting(f.ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.Equal(t, 30, days)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM retained_port_states`))
	before := f.inventory()
	require.Len(t, before.Hosts, 2)
	assert.True(t, before.Hosts[slow].SlowScan)
	assert.Equal(t, 1, before.Hosts[slow].OpenPorts)
	assert.Equal(t, 2, before.Hosts[slow].ObservedPorts)

	hostScans, jobs := f.purge(RetentionLimits{})
	assert.Zero(t, hostScans+jobs, "limits of 0 delete nothing")
	assert.Equal(t, 3, f.count(`SELECT COUNT(*) FROM scan_jobs`))

	hostScans, jobs = f.purge(RetentionLimits{MaxAgeDays: days})
	assert.Equal(t, 3, hostScans)
	assert.Equal(t, 3, jobs, "a scan without results expires too")
	assert.False(t, f.jobExists(unresolved))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM port_scans`))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM host_scan_timings`))
	assert.Equal(t, before, f.inventory())

	hostScans, jobs = f.purge(RetentionLimits{MaxAgeDays: days})
	assert.Zero(t, hostScans+jobs, "a second cleanup finds nothing")
	assert.Equal(t, before, f.inventory())
}

// TestRetentionCountsScansPerHost covers the count limit: a scan counts once
// however it is recorded, active scans neither count nor go, and a scan goes
// only when no host needs it.
func TestRetentionCountsScansPerHost(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	busy, quiet := f.host("192.0.2.1"), f.host("192.0.2.2")

	shared := f.job("completed", 50*day, "")
	for _, id := range []uuid.UUID{busy, quiet} {
		f.port(shared, id, 22, "open", "1")
		f.port(shared, id, 23, "open", "1")
		f.timing(shared, id, 500, 100)
	}
	timedOnly := f.job("completed", 40*day, "")
	f.timing(timedOnly, busy, 20000, 100)
	failed := f.job("failed", 30*day, "")
	f.port(failed, busy, 80, "open", "1")
	f.timing(failed, busy, 90000, 10)
	latest := f.job("completed", 20*day, "")
	f.port(latest, busy, 22, "closed", "")
	running, pending := f.job("running", 90*day, ""), f.job("pending", 90*day, "")
	f.port(running, busy, 8080, "open", "1")
	f.port(pending, busy, 8081, "open", "1")
	before := f.inventory()
	require.True(t, before.Hosts[busy].SlowScan, "the latest completed timing is the timing-only scan's")

	hostScans, jobs := f.purge(RetentionLimits{MaxScansPerHost: 3})
	assert.Equal(t, 1, hostScans, "four finished scans, one over the limit")
	assert.Zero(t, jobs, "the other host still needs the shared scan")
	assert.Equal(t, 1, f.hostScans(quiet))
	assert.True(t, f.jobExists(timedOnly), "a scan with only a timing counts")
	assert.Equal(t, before, f.inventory())

	hostScans, jobs = f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 2, hostScans)
	assert.Equal(t, 2, jobs)
	assert.True(t, f.jobExists(shared))
	assert.True(t, f.jobExists(latest))
	assert.False(t, f.jobExists(timedOnly))
	assert.False(t, f.jobExists(failed))
	assert.True(t, f.jobExists(running))
	assert.True(t, f.jobExists(pending))
	assert.Equal(t, 3, f.hostScans(busy), "the latest and the two active ones")
	assert.Equal(t, before, f.inventory())

	// Both limits together: the age limit takes what the count limit keeps.
	hostScans, jobs = f.purge(RetentionLimits{MaxAgeDays: 25, MaxScansPerHost: 1})
	assert.Equal(t, 1, hostScans)
	assert.Equal(t, 1, jobs)
	assert.False(t, f.jobExists(shared))
	assert.True(t, f.jobExists(latest))
	assert.Equal(t, before, f.inventory())
}

// TestRetentionLaterScans checks that retained values give way to newer scans
// and come back when the newer scan is deleted, as older scans do.
func TestRetentionLaterScans(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	host := f.host("192.0.2.1")
	old := f.job("completed", 40*day, "")
	f.port(old, host, 22, "open", "1")
	f.port(old, host, 80, "open", "1")
	f.timing(old, host, 20000, 100)
	f.purge(RetentionLimits{MaxAgeDays: 30})
	retained := f.inventory()
	require.Equal(t, 2, retained.Hosts[host].OpenPorts)

	recent := f.job("completed", 2, "")
	f.port(recent, host, 80, "closed", "")
	f.port(recent, host, 443, "open", "2")
	f.timing(recent, host, 100, 100)
	now := f.inventory()
	assert.Equal(t, []KnownPort{
		{Port: 22, Protocol: "tcp", Open: true}, {Port: 80, Protocol: "tcp"}, {Port: 443, Protocol: "tcp", Open: true},
	}, now.KnownPorts[host])
	assert.False(t, now.Hosts[host].SlowScan)
	services, _, err := NewServiceInventoryRepository(f.db).ListServices(
		f.ctx, &ServiceListFilters{Attention: ServiceSignalNew}, 0, 10)
	require.NoError(t, err)
	require.Len(t, services, 1, "the deleted scan is still the first, so only 443 is new")
	assert.Equal(t, []string{"443/tcp"}, services[0].Ports)

	require.NoError(t, NewScanRepository(f.db).DeleteScan(f.ctx, recent))
	// Only the history goes back. What the deleted scan found is still the state of the
	// listeners: port 80 is closed, and nothing says what runs on port 443. Port 22 was
	// found too long ago to infer something from it.
	after := f.inventory()
	assert.Equal(t, []string{"443/tcp"}, after.Hosts[host].OpenPortKeys)
	assert.Equal(t, now.KnownPorts[host], after.KnownPorts[host])
	assert.Equal(t, now.PortCounts, after.PortCounts)
	assert.Equal(t, []string{"22/tcp svc Product", "443/tcp unknown "}, f.services())
	assert.Equal(t, []int{2, 3}, []int{after.Hosts[host].OpenPorts, after.Hosts[host].ObservedPorts})
	assert.True(t, after.Hosts[host].SlowScan)
}

// TestRetentionMergedHosts merges two hosts with retained values.
func TestRetentionMergedHosts(t *testing.T) {
	t.Parallel() // each test has databases of its own
	merged := func(purge bool) (inventory, uuid.UUID) {
		f := newMigratedRetentionFixture(t)
		target, source := f.host("192.0.2.1"), f.host("192.0.2.2")
		older, newer := f.job("completed", 50*day, ""), f.job("completed", 40*day, "")
		f.port(older, target, 22, "open", "1")
		f.port(older, target, 80, "closed", "")
		f.port(newer, source, 22, "closed", "")
		f.port(newer, source, 80, "open", "2")
		f.timing(older, target, 100, 100)
		f.timing(newer, source, 20000, 100)
		if purge {
			f.purge(RetentionLimits{MaxAgeDays: 30})
		}
		_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
		require.NoError(t, err)
		return f.inventory(), target
	}
	want, wantID := merged(false)
	got, gotID := merged(true)
	require.True(t, want.Hosts[wantID].SlowScan)
	assert.True(t, got.Hosts[gotID].SlowScan)
	// Only the state at the address that stays counts, although the other is newer.
	assert.Equal(t, []KnownPort{{Port: 22, Protocol: "tcp", Open: true}, {Port: 80, Protocol: "tcp"}},
		got.KnownPorts[gotID])
	assert.Equal(t, want.KnownPorts[wantID], got.KnownPorts[gotID])
	assert.Equal(t, want.Timing[wantID], got.Timing[gotID])
	assert.Equal(t, want.PortCounts, got.PortCounts)
}

// TestRetentionKeepsRecentScanRecords checks that scans something still
// depends on lose their results but not their record, until it has expired.
func TestRetentionKeepsRecentScanRecords(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	host := f.host("192.0.2.1")
	smartJob := func(hours int, stage string) uuid.UUID {
		id := f.job("completed", hours, "renamed")
		f.exec("UPDATE scan_jobs SET smart_stage=$2,stage_address='192.0.2.1',address_period=0 WHERE id=$1", id, stage)
		return id
	}
	kept := []uuid.UUID{
		f.job("completed", 3, "manual"),
		smartJob(5*day, StageOS),
		smartJob(20*day, StageFullTCP),
		smartJob(20*day, StageSample),
	}
	gone := []uuid.UUID{
		f.job("completed", 2*day, "manual"),
		smartJob(8*day, StageOS),
		smartJob(31*day, StageFullTCP),
		smartJob(31*day, StageSample),
	}
	for i, job := range append(append([]uuid.UUID{}, kept...), gone...) {
		f.port(job, host, 1000+i, "open", "1")
	}
	newest := f.job("completed", 1, "manual")
	f.port(newest, host, 22, "open", "1")
	before := f.inventory()

	hostScans, jobs := f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 8, hostScans)
	assert.Equal(t, 4, jobs)
	assert.Equal(t, 1, f.hostScans(host))
	for _, id := range kept {
		assert.True(t, f.jobExists(id))
	}
	for _, id := range gone {
		assert.False(t, f.jobExists(id))
	}
	taken, err := NewSmartScanRepository(f.db).SmartScanStageTaken(f.ctx,
		StageKey{Address: "192.0.2.1", Stage: StageFullTCP}, time.Now().Add(-30*day*time.Hour))
	require.NoError(t, err)
	assert.True(t, taken, "the full TCP cooldown still holds")
	assert.Equal(t, before, f.inventory())

	f.exec(`UPDATE scan_jobs SET created_at = created_at - INTERVAL '31 days',
		started_at = started_at - INTERVAL '31 days', completed_at = completed_at - INTERVAL '31 days'
		WHERE id <> $1`, newest)
	_, jobs = f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 4, jobs, "the emptied records go once nothing depends on them")
}

// TestRetentionKeepsRecentlyFinishedScans has scans that waited or ran for days:
// a failure stays while it is listed as unresolved, which goes by when it ended.
func TestRetentionKeepsRecentlyFinishedScans(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	host := f.host("192.0.2.1")
	// job adds a failed scan with one result, created and ended hours ago.
	job := func(created, ended int, hasEnd bool) uuid.UUID {
		id := f.job("failed", created, "")
		f.exec(`UPDATE scan_jobs SET started_at = NOW() - make_interval(hours => $2::int),
				completed_at = CASE WHEN $3 THEN NOW() - make_interval(hours => $2::int) END,
				execution_details = jsonb_build_object('scan_targets', jsonb_build_array(id::text))
			WHERE id = $1`, id, ended, hasEnd)
		f.port(id, host, 22, "open", "1")
		return id
	}
	recent := []uuid.UUID{job(5*day, 23, true), job(5*day, 22, false)}
	old := []uuid.UUID{job(5*day, 25, true), job(5*day, 26, false)}
	latest := f.job("completed", 1, "")
	f.port(latest, host, 22, "open", "1")

	unresolved := func() []uuid.UUID {
		scans, _, err := NewScanRepository(f.db).ListScans(f.ctx, ScanFilters{Unresolved: true}, 0, 10)
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(scans))
		for _, scan := range scans {
			ids = append(ids, scan.ID)
		}
		return ids
	}
	require.ElementsMatch(t, recent, unresolved())
	hostScans, jobs := f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 4, hostScans)
	assert.Equal(t, 2, jobs)
	assert.ElementsMatch(t, recent, unresolved())
	for _, id := range old {
		assert.False(t, f.jobExists(id))
	}
}

// TestRetentionPreservesRandomHistory purges random history in steps and
// compares the whole inventory with what it was before the first one.
func TestRetentionPreservesRandomHistory(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	const hosts, scans = 6, 3 * retentionJobsPerBatch
	rng := rand.New(rand.NewPCG(1769, 89))
	ids := make([]uuid.UUID, hosts)
	for i := range ids {
		ids[i] = f.host(fmt.Sprintf("192.0.2.%d", i+1))
	}
	states := []string{"open", "open", "closed", "filtered"}
	for i := range scans {
		job := f.job([]string{"completed", "completed", "failed"}[rng.IntN(3)], (scans-i+2)*day/2+1, "")
		for _, id := range ids {
			if rng.IntN(4) == 0 {
				continue
			}
			for port := 1; port <= 8; port++ {
				if rng.IntN(3) == 0 {
					f.port(job, id, port, states[rng.IntN(len(states))], fmt.Sprintf("1.%d", rng.IntN(4)))
				}
			}
			if rng.IntN(2) == 0 {
				f.timing(job, id, 5000+rng.IntN(20000), 50+rng.IntN(200))
			}
		}
	}
	before := f.inventory()
	require.NotEmpty(t, before.Services)
	require.NotEmpty(t, before.Slow)

	for _, limits := range []RetentionLimits{
		{MaxAgeDays: 30}, {MaxScansPerHost: 20}, {MaxAgeDays: 9, MaxScansPerHost: 9},
		{MaxScansPerHost: 1}, {MaxAgeDays: 1},
	} {
		hostScans, _ := f.purge(limits)
		assert.Positive(t, hostScans)
		if limits.MaxScansPerHost > 0 {
			for _, id := range ids {
				assert.LessOrEqual(t, f.hostScans(id), limits.MaxScansPerHost)
			}
		}
		require.Equal(t, before, f.inventory(), "after %+v", limits)
	}
}

// TestRetentionYieldsToLocks checks that a purge leaves alone a scan another
// transaction holds, rolls back when cancelled, and does not wait forever.
func TestRetentionYieldsToLocks(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newMigratedRetentionFixture(t)
	host := f.host("192.0.2.1")
	job := f.job("completed", 40*day, "")
	f.port(job, host, 22, "open", "1")
	limits := RetentionLimits{MaxAgeDays: 30}

	tx, err := f.db.BeginTxx(f.ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(f.ctx, `SELECT 1 FROM scan_jobs WHERE id = $1 FOR UPDATE`, job)
	require.NoError(t, err)
	n, more, err := f.repo.PurgeHost(f.ctx, host, limits)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.False(t, more)
	_, err = tx.ExecContext(f.ctx, `SELECT 1 FROM hosts WHERE id = $1 FOR UPDATE`, host)
	require.NoError(t, err)

	short, cancel := context.WithTimeout(f.ctx, 100*time.Millisecond)
	defer cancel()
	_, _, err = f.repo.PurgeHost(short, host, limits)
	require.Error(t, err, "cancelled while it waits")
	_, _, err = f.repo.PurgeHost(f.ctx, host, limits)
	require.Error(t, err, "gives up on a held host")
	require.NoError(t, tx.Rollback())
	assert.Equal(t, 1, f.hostScans(host))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM retained_port_states`))

	n, _, err = f.repo.PurgeHost(f.ctx, host, limits)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

// TestRetentionPreservesOldPortsAndDecisions checks that purging scans older
// than 365 days never removes hosts, names, user decisions, or ports last seen
// more than a year ago on a host that is still shown (E1, E3).
func TestRetentionPreservesOldPortsAndDecisions(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)

	host := f.host("192.0.2.50")
	f.exec(`UPDATE hosts SET
		custom_name = 'edge-router.example.test',
		hostname = 'router01.example.test',
		hostname_source = 'manual',
		device_type = 'router',
		device_type_source = 'confirmed',
		tags = ARRAY['core', 'edge'],
		notes = 'Do not touch'
		WHERE id = $1`, host)

	oldScan := f.job("completed", 400*day, "")
	f.port(oldScan, host, 22, "open", "9.6")
	f.port(oldScan, host, 443, "open", "1.26")
	f.timing(oldScan, host, 1500, 100)

	before := f.inventory()
	require.Contains(t, before.Hosts, host)
	require.Equal(t, 2, before.Hosts[host].OpenPorts)

	hostScans, jobs := f.purge(RetentionLimits{MaxAgeDays: 365})
	assert.Equal(t, 1, hostScans)
	assert.Equal(t, 1, jobs)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM port_scans WHERE host_id = $1`, host))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM scan_jobs WHERE id = $1`, oldScan))

	after := f.inventory()
	assert.Equal(t, before, after)
	assert.Equal(t, "edge-router.example.test", *after.Hosts[host].CustomName)
	assert.Equal(t, "router", *after.Hosts[host].DeviceType)
	assert.Equal(t, "confirmed", *after.Hosts[host].DeviceTypeSource)
	assert.Equal(t, []string{"core", "edge"}, []string(after.Hosts[host].Tags))
	assert.Equal(t, "Do not touch", *after.Hosts[host].Notes)
	assert.Equal(t, []KnownPort{
		{Port: 22, Protocol: "tcp", Open: true},
		{Port: 443, Protocol: "tcp", Open: true},
	}, after.KnownPorts[host])
}

// TestRetentionEventLogs covers host_timeout_events, host_status_events,
// discovery_jobs, and webhook_delivery_log: 0 removes nothing, expired rows go
// in batches, and rows still needed by alerts, active jobs, idle networks, or
// unattempted webhooks stay.
func TestRetentionEventLogs(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)

	host := f.host("192.0.2.60")
	activeNet := uuid.New()
	idleNet := uuid.New()
	f.exec(`INSERT INTO networks (id, name, cidr) VALUES
		($1, 'active-net', '192.0.2.0/25'::cidr),
		($2, 'idle-net', '192.0.2.128/25'::cidr)`, activeNet, idleNet)

	// Discovery jobs:
	// - activeNet: 2 old completed jobs + 1 recent completed job -> both old go
	// - idleNet: 2 old completed jobs, no recent job -> older goes, latest old stays
	// - ad-hoc (network_id NULL): 1 old completed -> goes
	// - running old job -> stays (and protects its timeout event)
	// - pending old job -> stays
	// - failed job created 400d ago but completed 2h ago -> stays (24h window)
	oldActive1, oldActive2, recentActive := uuid.New(), uuid.New(), uuid.New()
	oldIdleOlder, oldIdleLatest := uuid.New(), uuid.New()
	oldAdHoc, oldRunning, oldPending, recentlyFinished := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	f.exec(`INSERT INTO discovery_jobs
		(id, network_id, network, method, status, created_at, started_at, completed_at) VALUES
		($1, $10, '192.0.2.0/25'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '420 days', NOW() - INTERVAL '420 days', NOW() - INTERVAL '420 days'),
		($2, $10, '192.0.2.0/25'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '390 days', NOW() - INTERVAL '390 days', NOW() - INTERVAL '390 days'),
		($3, $10, '192.0.2.0/25'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days'),
		($4, $11, '192.0.2.128/25'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '430 days', NOW() - INTERVAL '430 days', NOW() - INTERVAL '430 days'),
		($5, $11, '192.0.2.128/25'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days'),
		($6, NULL, '198.51.100.0/24'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '410 days', NOW() - INTERVAL '410 days', NOW() - INTERVAL '410 days'),
		($7, $10, '192.0.2.0/25'::cidr, 'ping', 'running',
			NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days', NULL),
		($8, $10, '192.0.2.0/25'::cidr, 'ping', 'pending', NOW() - INTERVAL '400 days', NULL, NULL),
		($9, $10, '192.0.2.0/25'::cidr, 'ping', 'failed',
			NOW() - INTERVAL '400 days', NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours')`,
		oldActive1, oldActive2, recentActive, oldIdleOlder, oldIdleLatest,
		oldAdHoc, oldRunning, oldPending, recentlyFinished, activeNet, idleNet)

	// Host timeout events:
	// - oldActive1 (not kept) -> goes
	// - scan (no discovery) -> goes
	// - oldIdleLatest (kept as idleNet's latest discovery) -> stays
	// - oldRunning (active discovery) -> stays
	// - recentActive (within 365d) -> stays
	f.exec(`INSERT INTO host_timeout_events (host_id, source, discovery_run_id, recorded_at) VALUES
		($1, 'discovery', $2, NOW() - INTERVAL '420 days'),
		($1, 'scan',      NULL, NOW() - INTERVAL '400 days'),
		($1, 'discovery', $3, NOW() - INTERVAL '400 days'),
		($1, 'discovery', $4, NOW() - INTERVAL '400 days'),
		($1, 'discovery', $5, NOW() - INTERVAL '10 days')`,
		host, oldActive1, oldIdleLatest, oldRunning, recentActive)

	// Host status events:
	// - old evaluated (410d ago, before oldRunning/recentlyFinished) -> goes
	// - old unevaluated pending alert (410d ago) -> kept
	// - recent evaluated (10d ago) -> kept
	f.exec(`INSERT INTO host_status_events
		(host_id, from_status, to_status, changed_at, source, alert_evaluated_at) VALUES
		($1, 'up',   'gone', NOW() - INTERVAL '410 days', 'discovery', NOW() - INTERVAL '410 days'),
		($1, 'gone', 'up',   NOW() - INTERVAL '410 days', 'discovery', NULL),
		($1, 'up',   'gone', NOW() - INTERVAL '10 days',  'discovery', NOW() - INTERVAL '10 days')`,
		host)

	// Webhook delivery logs: old delivered (goes), old failed with attempts (goes),
	// old unattempted (kept), recent delivered (kept)
	epID := uuid.New()
	f.exec(`INSERT INTO webhook_endpoints (id, url, secret, events, enabled)
		VALUES ($1, 'https://hooks.example.test/retention', 'secret', ARRAY['host.offline'], true)`, epID)
	f.exec(`INSERT INTO webhook_delivery_log
		(endpoint_id, event_type, payload, status_code, attempt_count, last_error, delivered_at, created_at) VALUES
		($1, 'host.offline', '{}'::jsonb, 200, 1, NULL, NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days'),
		($1, 'host.offline', '{}'::jsonb, 500, 3, 'non-2xx response: 500', NULL, NOW() - INTERVAL '400 days'),
		($1, 'host.offline', '{}'::jsonb, NULL, 0, NULL, NULL, NOW() - INTERVAL '400 days'),
		($1, 'host.offline', '{}'::jsonb, 200, 1, NULL, NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days')`,
		epID)

	// 0 days deletes nothing from any of the four tables.
	for name, fn := range map[string]func() (int, bool, error){
		"timeout":   func() (int, bool, error) { return f.repo.DeleteExpiredTimeoutEvents(f.ctx, 0) },
		"status":    func() (int, bool, error) { return f.repo.DeleteExpiredStatusEvents(f.ctx, 0) },
		"discovery": func() (int, bool, error) { return f.repo.DeleteExpiredDiscoveryJobs(f.ctx, 0) },
		"webhook":   func() (int, bool, error) { return f.repo.DeleteExpiredWebhookLogs(f.ctx, 0) },
	} {
		n, more, err := fn()
		require.NoError(t, err, name)
		assert.Zero(t, n, name)
		assert.False(t, more, name)
	}

	// Purge at 365 days (timeout events first, then status events, discovery jobs, webhook logs).
	n, more, err := f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.False(t, more)
	assert.Equal(t, 3, f.count(`SELECT COUNT(*) FROM host_timeout_events`))
	assert.Equal(t, 1, f.count(
		`SELECT COUNT(*) FROM host_timeout_events WHERE discovery_run_id = $1`, oldIdleLatest))

	n, more, err = f.repo.DeleteExpiredStatusEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.False(t, more)
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM host_status_events`))
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM host_status_events WHERE alert_evaluated_at IS NULL`))

	n, more, err = f.repo.DeleteExpiredDiscoveryJobs(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 4, n) // oldActive1, oldActive2, oldIdleOlder, oldAdHoc
	assert.False(t, more)
	for _, kept := range []uuid.UUID{recentActive, oldIdleLatest, oldRunning, oldPending, recentlyFinished} {
		assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM discovery_jobs WHERE id = $1`, kept),
			"expected discovery job %s to stay", kept)
	}
	for _, gone := range []uuid.UUID{oldActive1, oldActive2, oldIdleOlder, oldAdHoc} {
		assert.Zero(t, f.count(`SELECT COUNT(*) FROM discovery_jobs WHERE id = $1`, gone),
			"expected discovery job %s to be deleted", gone)
	}

	n, more, err = f.repo.DeleteExpiredWebhookLogs(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.False(t, more)
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM webhook_delivery_log`))

	// Second pass is a no-op.
	for name, fn := range map[string]func() (int, bool, error){
		"timeout":   func() (int, bool, error) { return f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365) },
		"status":    func() (int, bool, error) { return f.repo.DeleteExpiredStatusEvents(f.ctx, 365) },
		"discovery": func() (int, bool, error) { return f.repo.DeleteExpiredDiscoveryJobs(f.ctx, 365) },
		"webhook":   func() (int, bool, error) { return f.repo.DeleteExpiredWebhookLogs(f.ctx, 365) },
	} {
		n, more, err := fn()
		require.NoError(t, err, name)
		assert.Zero(t, n, name)
		assert.False(t, more, name)
	}
}

// TestRetentionEventLogs_BatchingAndSkipLocked verifies that deletes run in
// retentionRowsPerBatch chunks and skip rows locked by another transaction.
func TestRetentionEventLogs_BatchingAndSkipLocked(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)

	host := f.host("192.0.2.61")
	total := retentionRowsPerBatch + 25
	f.exec(`INSERT INTO host_timeout_events (host_id, source, recorded_at)
		SELECT $1, 'scan', NOW() - INTERVAL '400 days' - (g || ' seconds')::interval
		FROM generate_series(1, $2) g`, host, total)

	// Lock the oldest row in a concurrent transaction.
	tx, err := f.db.BeginTxx(f.ctx, nil)
	require.NoError(t, err)
	defer rollbackTx(tx)
	var lockedID uuid.UUID
	require.NoError(t, tx.GetContext(f.ctx, &lockedID,
		`SELECT id FROM host_timeout_events ORDER BY recorded_at LIMIT 1 FOR UPDATE`))

	n1, more1, err := f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, retentionRowsPerBatch, n1)
	assert.True(t, more1)

	n2, more2, err := f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, total-retentionRowsPerBatch-1, n2, "locked row is skipped")
	assert.False(t, more2)
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM host_timeout_events WHERE id = $1`, lockedID))

	require.NoError(t, tx.Rollback())
	n3, more3, err := f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 1, n3)
	assert.False(t, more3)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM host_timeout_events`))
}

// TestRetentionPreservesSmartScanDecisionsOnReopenedPorts checks that purging
// old port_scans preserves Smart Scan's openedSinceSQL decision (E1, E3) for:
//   - a port opened, closed, and reopened after a service scan;
//   - a port reopened before a service scan and seen open again afterwards;
//   - a port never closed;
//   - a port closed now;
//   - a port reopened across multiple close/reopen cycles purged in two passes;
//   - a pre-016 retained_port_states row whose reopened_at is NULL.
func TestRetentionPreservesSmartScanDecisionsOnReopenedPorts(t *testing.T) {
	t.Parallel()

	decide := func(f *retentionFixture, hostID uuid.UUID) ScanDecision {
		f.t.Helper()
		h, err := NewHostRepository(f.db).GetHost(f.ctx, hostID)
		require.NoError(f.t, err)
		knowledge, err := NewSmartScanRepository(f.db).Knowledge(f.ctx, []uuid.UUID{hostID})
		require.NoError(f.t, err)
		k := knowledge[hostID]
		return DecideScan(ScanRequest{Intent: IntentAuto, Now: time.Now()}, h, k, k.History, false)
	}

	serviceScan := func(f *retentionFixture, ip string, daysAgo int) {
		f.t.Helper()
		id := f.job("completed", daysAgo*day, "services")
		f.exec(`UPDATE scan_jobs
			SET smart_stage = $2, stage_address = $3::inet, address_period = address_period($3::inet)
			WHERE id = $1`, id, StageServices, ip)
		// The earlier port expansion has already established coverage.
		f.exec(`UPDATE hosts h SET regular_port_scan = ROW(h.ip_address, h.mac_address,
			j.started_at - interval '1 day', address_period(h.ip_address))::evidence_origin
			FROM scan_jobs j WHERE j.id = $1 AND h.ip_address = $2::inet`, id, ip)
	}

	type observation struct {
		daysAgo int
		state   string
	}

	cases := []struct {
		name            string
		ip              string
		obs             []observation
		serviceScanDays int
		wantStage       string
	}{
		{
			name: "reopened after service scan still triggers service scan",
			ip:   "192.0.2.81",
			obs: []observation{
				{10, "open"},
				{6, "closed"},
				{3, "open"},
			},
			serviceScanDays: 5,
			wantStage:       StageServices,
		},
		{
			name: "reopened before service scan does not trigger redundant service scan",
			ip:   "192.0.2.82",
			obs: []observation{
				{10, "open"},
				{6, "closed"},
				{5, "open"},
				{2, "open"},
			},
			serviceScanDays: 4,
			wantStage:       StageIdentify,
		},
		{
			name: "never closed port does not look newly opened",
			ip:   "192.0.2.83",
			obs: []observation{
				{10, "open"},
				{2, "open"},
			},
			serviceScanDays: 5,
			wantStage:       StageIdentify,
		},
		{
			name: "closed now port does not trigger service scan",
			ip:   "192.0.2.84",
			obs: []observation{
				{10, "open"},
				{6, "closed"},
				{3, "open"},
				{2, "closed"},
			},
			serviceScanDays: 5,
			wantStage:       StagePorts,
		},
		{
			name: "reopened several times keeps latest reopening",
			ip:   "192.0.2.85",
			obs: []observation{
				{20, "open"},
				{15, "closed"},
				{12, "open"},
				{6, "closed"},
				{3, "open"},
				{2, "open"},
			},
			serviceScanDays: 5,
			wantStage:       StageServices,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMigratedRetentionFixture(t)
			host := f.host(tc.ip)
			f.exec(`UPDATE hosts SET custom_name = 'reopen-test.example.test' WHERE id = $1`, host)
			for _, o := range tc.obs {
				job := f.job("completed", o.daysAgo*day, "")
				f.port(job, host, 8080, o.state, "")
			}
			serviceScan(f, tc.ip, tc.serviceScanDays)

			before := decide(f, host)
			assert.Equal(t, tc.wantStage, before.Stage)

			// First purge older half (for multi-cycle cases), then purge down to 1 day.
			f.purge(RetentionLimits{MaxAgeDays: 10})
			assert.Equal(t, before, decide(f, host), "decision after partial cleanup")

			f.purge(RetentionLimits{MaxAgeDays: 1})
			assert.Zero(t, f.count(`SELECT COUNT(*) FROM port_scans WHERE host_id = $1`, host))
			assert.Equal(t, before, decide(f, host), "decision after full cleanup")
		})
	}

	t.Run("pre-016 retained row with NULL reopened_at keeps working", func(t *testing.T) {
		t.Parallel()
		f := newMigratedRetentionFixture(t)
		ip := "192.0.2.86"
		host := f.host(ip)
		f.exec(`UPDATE hosts SET custom_name = 'pre016-test.example.test' WHERE id = $1`, host)

		// Port opened 10d ago (never closed), already retained with reopened_at = NULL.
		oldJob := f.job("completed", 10*day, "")
		f.port(oldJob, host, 8080, "open", "")
		f.purge(RetentionLimits{MaxAgeDays: 1})
		f.exec(`UPDATE retained_port_states SET reopened_at = NULL WHERE host_id = $1`, host)

		serviceScan(f, ip, 5)
		assert.Equal(t, StageIdentify, decide(f, host).Stage,
			"pre-016 retained row for never-closed port falls back to first_open_at")

		// Now close at 4d and reopen at 2d, then purge again: reopened_at must be populated.
		closedJob := f.job("completed", 4*day, "")
		f.port(closedJob, host, 8080, "closed", "")
		reopenedJob := f.job("completed", 2*day, "")
		f.port(reopenedJob, host, 8080, "open", "")

		before := decide(f, host)
		assert.Equal(t, StageServices, before.Stage)

		f.purge(RetentionLimits{MaxAgeDays: 1})
		assert.Equal(t, before, decide(f, host))
	})
}

// TestRetentionPreservesKeptDiscoveryDiff verifies that keeping an idle
// network's latest discovery job also keeps the host_timeout_events and
// host_status_events that GetDiscoveryDiff reads for that run, while removing
// expired events from removed runs and outside its window.
func TestRetentionPreservesKeptDiscoveryDiff(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)

	idleNet := uuid.New()
	f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'idle-lab', '192.0.2.0/24'::cidr)`, idleNet)

	// Hosts in idleNet:
	// - newHost: discovered during idleLatest
	// - goneHost: timed out during idleLatest
	// - changedHost: existed before idleLatest, changed status during idleLatest
	// - unchangedHost: existed before idleLatest, unchanged during idleLatest
	newHost := f.host("192.0.2.10")
	goneHost := f.host("192.0.2.11")
	changedHost := f.host("192.0.2.12")
	unchangedHost := f.host("192.0.2.13")

	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '400 days' + INTERVAL '30 seconds' WHERE id = $1`, newHost)
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '450 days', status = 'gone' WHERE id = $1`, goneHost)
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '450 days' WHERE id = $1`, changedHost)
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '450 days' WHERE id = $1`, unchangedHost)

	idleOlder, idleLatest := uuid.New(), uuid.New()
	f.exec(`INSERT INTO discovery_jobs
		(id, network_id, network, method, status, created_at, started_at, completed_at) VALUES
		($1, $3, '192.0.2.0/24'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '440 days', NOW() - INTERVAL '440 days',
			NOW() - INTERVAL '440 days' + INTERVAL '2 minutes'),
		($2, $3, '192.0.2.0/24'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days',
			NOW() - INTERVAL '400 days' + INTERVAL '2 minutes')`,
		idleOlder, idleLatest, idleNet)

	// Clear trigger-generated status events from host updates above so we control exact rows.
	f.exec(`DELETE FROM host_status_events`)

	// Timeout events: one for idleOlder (should go), one for idleLatest (must stay).
	f.exec(`INSERT INTO host_timeout_events (host_id, source, discovery_run_id, recorded_at) VALUES
		($1, 'discovery', $2, NOW() - INTERVAL '440 days' + INTERVAL '1 minute'),
		($1, 'discovery', $3, NOW() - INTERVAL '400 days' + INTERVAL '1 minute')`,
		goneHost, idleOlder, idleLatest)

	// Status events: one during idleOlder (should go), one outside any run (should go),
	// and one during idleLatest's [created_at, completed_at] window (must stay).
	f.exec(`INSERT INTO host_status_events
		(host_id, from_status, to_status, changed_at, source, alert_evaluated_at) VALUES
		($1, 'down', 'up',
			NOW() - INTERVAL '440 days' + INTERVAL '1 minute', 'discovery', NOW() - INTERVAL '440 days'),
		($1, 'up', 'down',
			NOW() - INTERVAL '420 days', 'discovery', NOW() - INTERVAL '420 days'),
		($1, 'down', 'up',
			NOW() - INTERVAL '400 days' + INTERVAL '1 minute', 'discovery', NOW() - INTERVAL '400 days')`,
		changedHost)

	// The discovery window includes both endpoints. A gone status is
	// counted through the timeout event, even inside that window.
	f.exec(`INSERT INTO host_status_events
		(host_id, from_status, to_status, changed_at, source, alert_evaluated_at)
		SELECT $1::uuid, 'down', 'up', created_at, 'discovery', NOW() FROM discovery_jobs WHERE id = $2
		UNION ALL
		SELECT $1::uuid, 'up', 'down', completed_at, 'discovery', NOW() FROM discovery_jobs WHERE id = $2
		UNION ALL
		SELECT $1::uuid, 'up', 'gone', completed_at, 'discovery', NOW() FROM discovery_jobs WHERE id = $2`,
		changedHost, idleLatest)

	discRepo := NewDiscoveryRepository(f.db)
	beforeDiff, err := discRepo.GetDiscoveryDiff(f.ctx, idleLatest)
	require.NoError(t, err)
	require.Len(t, beforeDiff.NewHosts, 1)
	require.Len(t, beforeDiff.GoneHosts, 1)
	require.Len(t, beforeDiff.ChangedHosts, 1)
	require.Equal(t, 1, beforeDiff.UnchangedCount)

	// Run event/discovery cleanup at 365 days.
	nTE, _, err := f.repo.DeleteExpiredTimeoutEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 1, nTE, "only idleOlder's timeout event goes")

	nSE, _, err := f.repo.DeleteExpiredStatusEvents(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 3, nSE, "unrelated status events go")
	assert.Equal(t, 3, f.count(`SELECT COUNT(*) FROM host_status_events WHERE to_status <> 'gone'`))

	nDJ, _, err := f.repo.DeleteExpiredDiscoveryJobs(f.ctx, 365)
	require.NoError(t, err)
	assert.Equal(t, 1, nDJ, "idleOlder goes while idleLatest stays")

	afterDiff, err := discRepo.GetDiscoveryDiff(f.ctx, idleLatest)
	require.NoError(t, err)
	assert.Equal(t, beforeDiff, afterDiff)
}
