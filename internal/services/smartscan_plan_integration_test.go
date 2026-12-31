//go:build integration

package services

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestSmartPlansMatchGaps(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	ids := make([]uuid.UUID, 0)
	for i := 1; i <= 16; i++ {
		id := s.host(fmt.Sprintf("192.0.2.%d", i))
		ids = append(ids, id)
		if i != 1 {
			s.exec("UPDATE hosts SET os_source='manual',os_family='Linux' WHERE id=$1", id)
		}
		if i != 2 {
			s.exec("UPDATE hosts SET custom_name='fixture' WHERE id=$1", id)
		}
		if i == 2 || i >= 4 && i <= 6 || i == 12 || i == 13 || i >= 15 {
			s.port(id, "open", time.Now())
		}
	}
	s.exec(`INSERT INTO port_banners(host_id,port,service,origin)
		SELECT id,$1,'http',ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
		FROM hosts WHERE id IN ($2,$3,$4,$5,$6,$7)`, storedPort, ids[1], ids[4], ids[5], ids[12], ids[14], ids[15])
	s.namedPort(ids[0])
	s.exec("UPDATE hosts SET device_type='server', device_type_source='manual' WHERE id=$1", ids[0])
	s.exec(`UPDATE hosts SET device_type='server', device_type_source='manual',
		last_seen=now()-interval '40 days' WHERE id IN ($1,$2)`, ids[5], ids[12])
	s.exec("UPDATE hosts SET ignore_scanning=true WHERE id=$1", ids[6])
	s.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", ids[7])
	s.exec("INSERT INTO network_exclusions(excluded_cidr,enabled) VALUES ('192.0.2.9/32',true)")
	s.exec(`INSERT INTO scan_jobs(status,started_at,smart_stage,stage_address,address_period)
		VALUES('running',now(),'port_expansion','192.0.2.10',0)`)
	s.exec("UPDATE hosts SET status='down' WHERE id IN ($1,$2,$3)", ids[10], ids[11], ids[12])
	s.exec("UPDATE hosts SET status='gone' WHERE id=$1", ids[13])
	s.exec(`UPDATE hosts SET device_type='router',device_type_source='confirmed',
  vendor='Ubiquiti' WHERE id=$1`, ids[14])
	s.exec(`UPDATE hosts SET device_type='printer',device_type_source='confirmed',
  vendor='HP' WHERE id=$1`, ids[15])
	s.portState(ids[15], 631, "open", time.Now())
	plans := map[string][]uuid.UUID{}
	for i, want := range []string{stageOSDetection, stageIdentityEnrichment, stagePortExpansion,
		stageServiceScan, stageDeviceIdentification, stageRefresh, stageSkip, stageSkip, stageSkip, stageSkip,
		stageSkip, stageSkip, stageSkip, stageSkip, stageDeviceIdentification, stageDeviceIdentification} {
		got, err := svc.EvaluateHostByID(ctx, ids[i])
		require.NoError(t, err)
		assert.Equal(t, want, got.Stage, "host %d", i+1)
		if i >= 10 && i <= 12 {
			assert.Equal(t, db.ReasonDown, got.Reason)
		}
		if i >= 14 {
			wantVariant := []string{"ubiquiti.discovery", "hp.printer"}[i-14]
			require.Equal(t, wantVariant, got.variant)
			require.Equal(t, []string{"10001", "631"}[i-14], got.Ports)
			require.Equal(t, []string{"udp", "syn"}[i-14], got.ScanType)
			require.Contains(t, got.Reason, []string{"UniFi", "printer model"}[i-14])
		}
		plans[got.Stage] = append(plans[got.Stage], ids[i])
	}
	summary, err := svc.GetSuggestions(ctx, "")
	require.NoError(t, err)
	for gap, group := range map[string]SuggestionGroup{
		db.SmartGapNoOSInfo: summary.NoOSInfo, db.SmartGapNoPorts: summary.NoPorts,
		db.SmartGapNoServices: summary.NoServices, db.SmartGapStale: summary.Stale,
	} {
		matches, err := s.hosts.ListHostIDs(ctx, &db.HostFilters{Expr: &db.FilterExpr{
			Field: "smart_gap", Cmp: "is", Value: gap}}, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, plans[group.Action], matches, gap)
		assert.Equal(t, len(plans[group.Action]), group.Count, gap)
		var queued []uuid.UUID
		create := func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			queued = append(queued, in.TargetHostIDs[in.Targets[0]])
			return &db.Scan{ID: uuid.New()}, nil
		}
		svc.scanRepo = &mockSmartScanRepo{createScanFn: create}
		_, err = svc.QueueBatch(ctx, BatchFilter{Stage: group.Action})
		require.NoError(t, err)
		assert.ElementsMatch(t, matches, queued, gap)
	}
	var variants []string
	svc.scanRepo = &mockSmartScanRepo{createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
		variants = append(variants, in.Smart.Variant+":"+in.Ports)
		return &db.Scan{ID: uuid.New()}, nil
	}}
	_, err = svc.QueueBatch(ctx, BatchFilter{HostIDs: ids[14:], Stage: stageDeviceIdentification})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"ubiquiti.discovery:10001", "hp.printer:631"}, variants)
	s.exec("UPDATE hosts SET ignore_scanning=true WHERE id=$1", ids[14])
	s.exec("INSERT INTO network_exclusions(excluded_cidr,enabled) VALUES ('192.0.2.16/32',true)")
	for _, id := range ids[14:] {
		got, err := svc.EvaluateHostByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, stageSkip, got.Stage)
	}
}

func TestSmartScanAttemptsFollowOwnership(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	const ip = "192.0.2.20"
	id := s.host(ip)
	dispatch := refreshDispatcher{db.NewScanRepository(s.db), make(chan uuid.UUID, 8)}
	svc := NewSmartScanService(s.db, nil, dispatch, discardLogger())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, _, err := svc.QueueSmartScan(ctx, id)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	require.Len(t, dispatch.queued, 1)
	job := <-dispatch.queued
	s.exec(`UPDATE scan_jobs SET execution_details=jsonb_set(execution_details,'{name}','"renamed"') WHERE id=$1`, job)
	check := func(stage string) {
		t.Helper()
		got, err := svc.EvaluateHostByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, stage, got.Stage)
	}
	check(stageSkip)
	s.exec("DELETE FROM hosts WHERE id=$1", id)
	id = s.host(ip)
	check(stagePortExpansion)
	jobs, err := db.NewRefreshRepository(s.db).Jobs(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	assert.Empty(t, jobs)
}

func TestRefreshIdentificationCoverage(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	id := s.host("192.0.2.30")
	s.exec("UPDATE hosts SET os_source='manual',os_family='Linux',custom_name='fixture' WHERE id=$1", id)
	s.exec(`INSERT INTO scan_jobs(status,created_at,started_at,completed_at,smart_stage,stage_variant,
		stage_address,address_period,execution_details)
		VALUES('completed',now(),now(),now(),'port_expansion',NULL,'192.0.2.30',0,'{}'),
		('completed',now(),now(),now(),'device_identification','full','192.0.2.30',0,'{"ports":"T:80,U:161"}')`)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	plan := func(want int) {
		t.Helper()
		steps, err := svc.refreshPlan(ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Len(t, steps, want)
		if want > 0 {
			assert.Equal(t, stageDeviceIdentification, steps[0].stage.Stage)
		}
	}
	plan(1)
	s.exec("UPDATE scan_jobs SET execution_details=jsonb_build_object('ports',$1::text) WHERE stage_variant='full'",
		svc.stageDeviceIdentification(ctx).Ports)
	plan(0)
	s.exec("DELETE FROM scan_jobs WHERE stage_variant='full'")
	s.port(id, "open", time.Now())
	s.exec(`INSERT INTO port_banners(host_id,port,service,origin)
		SELECT id,$1,'http',ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$2`, storedPort, id)
	s.exec("UPDATE hosts SET device_type='router',device_type_confidence=95 WHERE id=$1", id)
	plan(1)
	s.exec(`INSERT INTO identity_decisions VALUES
		(gen_random_uuid(),$1,'unknown','hardware',NULL,'',0,'','','','','','','',false,'',now())`, id)
	s.exec("INSERT INTO identity_live_decisions SELECT host_id,id FROM identity_decisions WHERE host_id=$1", id)
	plan(0)
	s.exec("DELETE FROM identity_live_decisions WHERE host_id=$1", id)
	plan(1)
}

func TestUDPOnlyRefreshUsesDefaultTCPAndClearsGap(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	id := inv.host("192.0.2.33")
	inv.exec(`UPDATE hosts SET os_source='manual',os_family='Linux',custom_name='fixture',
		device_type='server',device_type_source='manual',last_seen=now()-interval '40 days' WHERE id=$1`, id)
	inv.port(id, "open", time.Now())
	inv.exec(`INSERT INTO port_banners(host_id,port,service,origin)
		SELECT id,$1,'http',ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$2`, storedPort, id)

	repo := db.NewScanRepository(inv.db)
	dispatch := refreshDispatcher{repo, make(chan uuid.UUID, 1)}
	svc := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc.rawSockets = func() bool { return false }
	svc.portListResolver = &stubResolver{ports: "U:161,162"}
	filter := &db.HostFilters{Expr: &db.FilterExpr{Field: "smart_gap", Cmp: "is", Value: db.SmartGapStale}}
	assertGap := func(want ...uuid.UUID) {
		t.Helper()
		summary, err := svc.GetSuggestions(ctx, "")
		require.NoError(t, err)
		assert.Equal(t, len(want), summary.Stale.Count)
		matches, err := inv.hosts.ListHostIDs(ctx, filter, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, matches)
	}

	assertGap(id)
	preview, err := svc.EvaluateHostByID(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, stageRefresh, preview.Stage)
	assert.Equal(t, refreshPorts, preview.Ports)
	assert.Contains(t, preview.Reason, "default TCP ports")

	_, err = svc.QueueBatch(ctx, BatchFilter{})
	require.NoError(t, err)
	require.Len(t, dispatch.queued, 1)
	jobID := <-dispatch.queued
	job, err := repo.GetScan(ctx, jobID)
	require.NoError(t, err)
	assert.Equal(t, scanTypeConnect, job.ScanType)
	assert.Equal(t, preview.Ports, job.Ports)
	require.NoError(t, repo.StartScan(ctx, jobID))
	require.NoError(t, repo.CompleteScan(ctx, jobID))

	assertGap()
	preview, err = svc.EvaluateHostByID(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, stageSkip, preview.Stage)
	assert.Contains(t, preview.Reason, "tried recently")
}
