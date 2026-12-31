//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"time"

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
	id, other := f.host(ip), f.host("192.0.2.22")
	f.exec(`UPDATE hosts SET device_type='printer', device_type_source='manual', vendor='Example' WHERE id=$1`, id)
	f.exec(`UPDATE hosts SET knowledge_score=100 WHERE id=$1`, other)
	ports := NewPortScanRepository(f.db)
	os := f.job("running", 0, "OS check")
	f.exec("UPDATE scan_jobs SET smart_stage=$2 WHERE id=$1", os, StageOS)
	scan := f.job("running", 0, "regular scan")

	record := func(job uuid.UUID, probed int, scans ...*PortScan) {
		t.Helper()
		held, err := ports.StoreRegularScan(f.ctx, id, ip, f.read(time.Now()), scans, job, probed)
		require.NoError(t, err)
		require.True(t, held)
		require.NoError(t, NewScanRepository(f.db).CompleteScan(f.ctx, job))
	}
	record(os, 6)
	assertScoreViews(t, f, id, 45)
	narrow := f.job("running", 0, "one closed port")
	record(narrow, 1, &PortScan{JobID: narrow, Port: 81, Protocol: ProtocolTCP, State: "closed"})
	assertScoreViews(t, f, id, 45)
	record(scan, RegularPortScanMinPorts)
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
	f.listener(id, 80, "open", time.Now())
	f.listener(id, 443, "open", time.Now())
	f.grabProduct(id, ip, time.Now(), PortBanner{Port: 80, Service: new("http"), Version: new("nginx/1.26.3")})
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
