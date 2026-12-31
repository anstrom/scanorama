//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestKnowledgeScoreHostListScale(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	f.exec(`INSERT INTO hosts (ip_address, status, device_type, device_type_source)
		SELECT '2001:db8::'::inet + n, 'up', 'printer', 'manual'
		FROM generate_series(1, 10000) n`)
	repo := NewHostRepository(f.db)

	for _, sortBy := range []string{"last_seen", "knowledge_score"} {
		t.Run(sortBy, func(t *testing.T) {
			for range 3 {
				v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
				require.NoError(t, err)
				start := time.Now()
				page, total, err := repo.ListHosts(v.Context(f.ctx), &HostFilters{SortBy: sortBy}, 0, 50)
				elapsed := time.Since(start)
				v.Close()
				require.NoError(t, err)
				require.Len(t, page, 50)
				require.EqualValues(t, 10000, total)
				t.Log(elapsed)
			}
		})
	}
}

func TestKnowledgeScoreReadsIdentityWithoutRescan(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.20")
	repo := NewHostRepository(f.db)
	get := func() int {
		t.Helper()
		v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
		require.NoError(t, err)
		defer v.Close()
		host, err := repo.GetHost(v.Context(f.ctx), id)
		require.NoError(t, err)
		return host.KnowledgeScore
	}

	require.Zero(t, get())
	f.exec(`UPDATE hosts SET device_type='printer', device_type_source='manual', vendor='Example' WHERE id=$1`, id)
	require.Equal(t, 45, get(), "known type, manufacturer and embedded applicability")
}

func TestKnowledgeScoreMatchesViewsAndSchedule(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.21"
	id := f.host(ip)
	f.host("192.0.2.22")
	f.exec(`UPDATE hosts SET device_type='printer', device_type_source='manual', vendor='Example' WHERE id=$1`, id)
	var now time.Time
	require.NoError(t, f.db.GetContext(f.ctx, &now, "SELECT clock_timestamp()"))
	ports := NewPortScanRepository(f.db)
	os := f.job("running", 0, "OS check")
	f.exec("UPDATE scan_jobs SET smart_stage=$2 WHERE id=$1", os, StageOS)
	scan := f.job("running", 0, "regular scan")

	record := func(job uuid.UUID, probed int, scans ...*PortScan) {
		t.Helper()
		held, err := ports.StoreRegularScan(f.ctx, id, ip, f.read(now.Add(-time.Minute)), scans, job, probed)
		require.NoError(t, err)
		require.True(t, held)
	}
	record(os, 6)
	assertScoreViews(t, f, id, 45)
	narrow := f.job("running", 0, "one closed port")
	record(narrow, 1, &PortScan{JobID: narrow, Port: 81, Protocol: ProtocolTCP, State: "closed"})
	assertScoreViews(t, f, id, 45)
	record(scan, RegularPortScanMinPorts)
	assertScoreViews(t, f, id, 90)
	f.exec("INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,'02:00:5e:00:53:01')", id)
	assertScoreViews(t, f, id, 45)
	f.exec("DELETE FROM host_mac_conflicts WHERE host_id=$1", id)
	assertScoreViews(t, f, id, 90)
	choose := func(d identity.OperatorDecision) string {
		t.Helper()
		checked, err := identity.CheckDecision(d, testIdentityCatalog(t).ProductInfo)
		require.NoError(t, err)
		saved, err := NewDecisionRepository(f.db).Decide(f.ctx, id, checked)
		require.NoError(t, err)
		return saved.ID
	}
	decision := choose(identity.OperatorDecision{Action: identity.ActionSelect, Kind: productcatalog.Hardware,
		Scope: identity.HostScope(), Target: identity.Target{ProductID: "wiim-pro"}})
	assertScoreViews(t, f, id, 100)
	choose(identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{decision}})
	assertScoreViews(t, f, id, 90)

	// The service fraction credits identified ports only, using the same
	// definition as coverage. A guessed service name earns no service points.
	f.listener(id, 80, "open", now.Add(-time.Minute))
	f.listener(id, 443, "open", now.Add(-time.Minute))
	f.grabProduct(id, ip, now.Add(-time.Second), PortBanner{
		Port: 80, Service: new("http"), Version: new("nginx/1.26.3"),
	})
	assertScoreViews(t, f, id, 77)
	f.exec(`UPDATE port_banners SET origin.observed_at=now()-interval '40 days' WHERE host_id=$1`, id)
	assertScoreViews(t, f, id, 65)

	// An ownership change invalidates the regular scan along with its ports.
	f.exec("UPDATE address_periods SET period=period+1 WHERE ip_address=$1::inet", ip)
	assertScoreViews(t, f, id, 45)
}

func assertScoreViews(t *testing.T, f *retentionFixture, id uuid.UUID, want int) {
	t.Helper()
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	repo := NewHostRepository(f.db)
	filters := &HostFilters{
		SortBy: "knowledge_score", SortOrder: "desc",
		Expr: &FilterExpr{Field: "knowledge_score", Cmp: "gt", Value: "0"},
	}
	page, total, err := repo.ListHosts(ctx, filters, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	require.Equal(t, id, page[0].ID)
	require.Equal(t, want, page[0].KnowledgeScore)
	ids, err := repo.ListHostIDs(ctx, filters, 10)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{id}, ids)
	coverage, err := repo.HostCoverage(ctx, filters)
	require.NoError(t, err)
	require.Equal(t, float64(want), coverage.Score.Average)
	stats, err := NewStatsRepository(f.db).KnowledgeScoreStats(ctx)
	require.NoError(t, err)
	require.Equal(t, float64(want)/2, stats.Average)
	knowledge, err := NewSmartScanRepository(f.db).Knowledge(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	host := &Host{KnowledgeScore: 100}
	require.False(t, knowledge[id].MatchesScope(host, want, nil, false, v.at))
	require.True(t, knowledge[id].MatchesScope(host, want+1, nil, false, v.at))
}

func TestKnowledgeScoreUsesCurrentListenersAndFreshServices(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.45"
	id := f.host(ip)
	f.host("192.0.2.44")
	f.exec("UPDATE hosts SET device_type='printer', device_type_source='manual', vendor='Example' WHERE id=$1", id)
	var now time.Time
	require.NoError(t, f.db.GetContext(f.ctx, &now, "SELECT clock_timestamp()"))
	old := f.job("completed", 2, "previous address period")
	f.port(old, id, 80, "open", "1")
	f.exec("UPDATE address_periods SET period=period+1 WHERE ip_address=$1", ip)
	repo := NewHostRepository(f.db)
	ports := NewPortScanRepository(f.db)
	broad := f.job("completed", 1, "regular scan")
	read := f.read(now.Add(-time.Minute))
	held, err := ports.StoreRegularScan(f.ctx, id, ip, read, nil, broad, RegularPortScanMinPorts)
	requireHeld(t)(held, err)
	assertScoreViews(t, f, id, 90)
	assertPortCoverage(t, f, repo, id, 0, 0)

	age := f.job("completed", 40*24, "old service observation")
	f.port(age, id, 443, "open", "1")
	assertScoreViews(t, f, id, 65)
	assertPortCoverage(t, f, repo, id, 1, 0)
	f.grabProduct(id, ip, now.Add(-time.Second), PortBanner{
		Port: 443, Service: new("http"), Version: new("nginx/1.26.3"),
	})
	assertScoreViews(t, f, id, 90)
	assertPortCoverage(t, f, repo, id, 1, 1)
}

func assertPortCoverage(t *testing.T, f *retentionFixture, repo *HostRepository, id uuid.UUID, open, identified int) {
	t.Helper()
	details, err := repo.HostCoverageDetails(f.ctx, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, details, 1)
	require.Equal(t, open, details[0].OpenPorts)
	require.Equal(t, identified, details[0].IdentifiedPorts)
	coverage, err := repo.HostCoverage(f.ctx, &HostFilters{})
	require.NoError(t, err)
	require.Equal(t, min(1, open), coverage.WithOpenPorts)
	require.Equal(t, min(1, open-identified), coverage.MissingServices)
	_, total, err := repo.ListHosts(f.ctx, &HostFilters{
		Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "services"},
	}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, coverage.MissingServices, total)
}

func TestKnowledgeScoreIgnoresCopiedNames(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.110")
	repo := NewHostRepository(f.db)
	require.Zero(t, liveHostScore(t, f.ctx, repo, id))
	f.exec(`UPDATE hosts SET hostname='panel.example', hostname_source='mdns',
		mdns_name='panel.example', custom_name='panel.example' WHERE id=$1`, id)
	require.Zero(t, liveHostScore(t, f.ctx, repo, id))
}

func TestKnowledgeScoreRequiresCurrentOSObservation(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.111")
	p.exec("UPDATE hosts SET os_family='Linux', os_name='Debian', os_method='nmap' WHERE id=$1", id)
	require.Zero(t, liveHostScore(t, p.ctx, p.hosts, id))
	p.detect(id, detection{"Linux", "Debian", "", hoursAgo(1)})
	require.Equal(t, 10, liveHostScore(t, p.ctx, p.hosts, id))
	p.exec("UPDATE identity_observations SET observed_at=now()-interval '40 days' WHERE host_id=$1", id)
	require.Zero(t, liveHostScore(t, p.ctx, p.hosts, id))
}

func TestKnowledgeScoreRequiresDatedBanner(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.112"
	id := f.host(ip)
	now := time.Now()
	f.listener(id, 80, "open", now.Add(-time.Hour))
	f.grabProduct(id, ip, now.Add(-time.Minute), PortBanner{Port: 80, Service: new("http")})
	repo := NewHostRepository(f.db)
	require.Equal(t, 25, liveHostScore(t, f.ctx, repo, id))
	f.exec("UPDATE port_banners SET origin.observed_at=NULL WHERE host_id=$1", id)
	require.Zero(t, liveHostScore(t, f.ctx, repo, id))
}

func TestKnowledgeScoreRequiresCurrentSNMPReply(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.113"
	id := f.host(ip)
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
		VALUES($1,$2,$3,'udp',$4,$5,`+originSQL+`)`,
		f.job("completed", 0, ""), id, 161, "open", time.Now().Add(-time.Hour))
	repo := NewHostRepository(f.db)
	store := func(at time.Time) {
		t.Helper()
		requireHeld(t)(NewSNMPRepository(f.db).UpsertSNMPData(f.ctx, ip, &HostSNMPData{
			HostID: id, SysName: new("example-agent"), Read: f.read(at),
		}))
	}
	store(time.Now().Add(-40 * 24 * time.Hour))
	require.Zero(t, liveHostScore(t, f.ctx, repo, id))
	store(time.Now().Add(-time.Minute))
	require.Equal(t, 25, liveHostScore(t, f.ctx, repo, id))
}

func TestHostCoverageAddressesOnlyMatchesScoreFilter(t *testing.T) {
	f := newMergeFixture(t)
	a, b := f.host("192.0.2.46"), f.host("192.0.2.47")
	if a.String() > b.String() {
		a, b = b, a
	}
	f.set(b, "device_type='printer', device_type_source='manual', vendor='Example'")
	f.listener(a, 80, "open", time.Now().Add(-time.Minute))
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b}))
	filters := &HostFilters{AddressesOnly: true, Expr: &FilterExpr{Field: "knowledge_score", Cmp: "gt", Value: "40"}}
	page, total, err := f.hosts.ListHosts(f.ctx, filters, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, b, page[0].ID)
	c, err := f.hosts.HostCoverage(f.ctx, filters)
	require.NoError(t, err)
	require.Equal(t, 1, c.Total)
	require.Equal(t, float64(45), c.Score.Average)
	require.Zero(t, c.WithOpenPorts, "coverage excludes the other address's open listener")
	raw, err := f.hosts.GetByIP(f.ctx, page[0].IPAddress)
	require.NoError(t, err)
	require.Zero(t, raw.KnowledgeScore, "an address owner lookup does not calculate the score")
}
