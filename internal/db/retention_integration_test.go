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
	// migrated is false in a test that starts from an older schema.
	migrated bool
}

func newRetentionFixture(t *testing.T) *retentionFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database, cleanup, err := setupCleanMigrationDatabase(t.Context(), testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	return &retentionFixture{t: t, ctx: t.Context(), db: database, repo: NewRetentionRepository(database)}
}

func (f *retentionFixture) migrate() *retentionFixture {
	f.t.Helper()
	require.NoError(f.t, (&Migrator{db: f.db.DB}).Up(f.ctx))
	f.migrated = true
	return f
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
	if f.migrated {
		f.originOfPorts()
	}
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

// TestRetentionUpgrade upgrades a database with history and saved limits: the
// migration changes nothing, limits of 0 change nothing, and the first cleanup
// keeps the inventory it would otherwise lose.
func TestRetentionUpgrade(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newRetentionFixture(t)
	migrator := applyMigrationsBefore(f.ctx, t, f.db, "088")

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

	for range 2 { // applying it twice is harmless
		script, err := migrationFiles.ReadFile("089_scan_retention.sql")
		require.NoError(t, err)
		f.exec(string(script))
	}
	require.NoError(t, migrator.Up(f.ctx))

	days, err := NewSettingsRepository(f.db).GetIntSetting(f.ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.Equal(t, 30, days, "the saved limit survives the upgrade")
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM settings WHERE key = 'scan.default_timing'`), "088 ran too")
	assert.Equal(t, 4, f.count(`SELECT COUNT(*) FROM port_scans`), "the upgrade deletes nothing")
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
	f := newRetentionFixture(t).migrate()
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
	f := newRetentionFixture(t).migrate()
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
	// Only the history goes back. What the deleted scan found is still the newest
	// state of the listeners, so nothing says what runs on port 80, which it found
	// closed. Port 22 was found too long ago to infer something from it.
	after := f.inventory()
	known, kept := after.Hosts[host], retained.Hosts[host]
	assert.Equal(t, []string{"443/tcp"}, known.OpenPortKeys)
	assert.Equal(t, []KnownPort{
		{Port: 22, Protocol: "tcp", Open: true}, {Port: 80, Protocol: "tcp", Open: true}, {Port: 443, Protocol: "tcp"},
	}, after.KnownPorts[host])
	require.Len(t, after.Services, 2)
	assert.Equal(t, []string{"Product", "22/tcp", "", "80/tcp"}, []string{
		after.Services[0].Product, after.Services[0].Ports[0], after.Services[1].Product, after.Services[1].Ports[0]})
	after.Services = retained.Services
	known.OpenPortKeys = kept.OpenPortKeys
	after.Hosts[host], after.KnownPorts[host] = known, retained.KnownPorts[host]
	assert.Equal(t, retained, after)
}

// TestRetentionMergedHosts merges two hosts with retained values.
func TestRetentionMergedHosts(t *testing.T) {
	t.Parallel() // each test has databases of its own
	merged := func(purge bool) (inventory, uuid.UUID) {
		f := newRetentionFixture(t).migrate()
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
	// Port 22 was open at the address that stays, and closed at the other one.
	assert.Equal(t, []KnownPort{{Port: 22, Protocol: "tcp"}, {Port: 80, Protocol: "tcp", Open: true}},
		got.KnownPorts[gotID])
	assert.Equal(t, want.KnownPorts[wantID], got.KnownPorts[gotID])
	assert.Equal(t, want.Timing[wantID], got.Timing[gotID])
	assert.Equal(t, want.PortCounts, got.PortCounts)
}

// TestRetentionKeepsRecentScanRecords checks that scans something still
// depends on lose their results but not their record, until it has expired.
func TestRetentionKeepsRecentScanRecords(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newRetentionFixture(t).migrate()
	host := f.host("192.0.2.1")
	const osStage, fullTCP = "Smart Scan: 192.0.2.1 [os_detection]", "Smart Scan: 192.0.2.1 [full_tcp]"
	kept := []uuid.UUID{
		f.job("completed", 3, "manual"),
		f.job("completed", 5*day, osStage),
		f.job("completed", 20*day, fullTCP),
	}
	gone := []uuid.UUID{
		f.job("completed", 2*day, "manual"),
		f.job("completed", 8*day, osStage),
		f.job("completed", 31*day, fullTCP),
	}
	for i, job := range append(append([]uuid.UUID{}, kept...), gone...) {
		f.port(job, host, 1000+i, "open", "1")
	}
	newest := f.job("completed", 1, "manual")
	f.port(newest, host, 22, "open", "1")
	before := f.inventory()

	hostScans, jobs := f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 6, hostScans)
	assert.Equal(t, 3, jobs)
	assert.Equal(t, 1, f.hostScans(host))
	for _, id := range kept {
		assert.True(t, f.jobExists(id))
	}
	for _, id := range gone {
		assert.False(t, f.jobExists(id))
	}
	taken, err := NewSmartScanRepository(f.db).SmartScanStageTaken(f.ctx, fullTCP, time.Now().Add(-30*day*time.Hour))
	require.NoError(t, err)
	assert.True(t, taken, "the full TCP cooldown still holds")
	assert.Equal(t, before, f.inventory())

	f.exec(`UPDATE scan_jobs SET created_at = created_at - INTERVAL '31 days',
		started_at = started_at - INTERVAL '31 days', completed_at = completed_at - INTERVAL '31 days'
		WHERE id <> $1`, newest)
	_, jobs = f.purge(RetentionLimits{MaxScansPerHost: 1})
	assert.Equal(t, 3, jobs, "the emptied records go once nothing depends on them")
}

// TestRetentionKeepsRecentlyFinishedScans has scans that waited or ran for days:
// a failure stays while it is listed as unresolved, which goes by when it ended.
func TestRetentionKeepsRecentlyFinishedScans(t *testing.T) {
	t.Parallel() // each test has databases of its own
	f := newRetentionFixture(t).migrate()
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
	f := newRetentionFixture(t).migrate()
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
	f := newRetentionFixture(t).migrate()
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
