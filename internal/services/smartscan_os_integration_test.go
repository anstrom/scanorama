//go:build integration

package services

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/profiles"
)

type recordFamily struct{ family string }

func (r *recordFamily) Resolve(_ context.Context, _ string, host *db.Host) string {
	r.family = ""
	if host.OSFamily != nil {
		r.family = *host.OSFamily
	}
	return ""
}

// A stale display value must not suppress the next OS observation. No scan
// runs: the dispatcher accepts the jobs without starting a worker.
func TestSmartScanOSPlanning(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	const network = "192.0.2.0/24"
	host := func(ip string, days int) uuid.UUID {
		id := s.host(ip)
		s.exec(`UPDATE hosts SET os_family='Windows', os_source='detected', os_detected_at=now(),
			hostname='desk.example.com', hostname_source='manual',
			device_type='server', device_type_source='manual' WHERE id=$1`, id)
		s.exec(`INSERT INTO identity_observations(host_id,address,observed_mac,period,source,state,evidence,observed_at)
			SELECT id,ip_address,mac_address,address_period(ip_address),'host-os','',
				'[{"signal":"os","family":"Linux","name":"Test OS","accuracy":93,"open_and_closed_tcp":true}]',
				now() - make_interval(days => $2) FROM hosts WHERE id=$1`, id, days)
		return id
	}
	manual, confirmed := host("192.0.2.1", 1), host("192.0.2.2", 40)
	s.exec(`UPDATE hosts SET os_source='manual' WHERE id=$1`, manual)
	s.exec(`UPDATE hosts SET os_source='confirmed' WHERE id=$1`, confirmed)
	current, due := host("192.0.2.3", 20), host("192.0.2.4", 22)
	expired, unknown := host("192.0.2.5", 31), host("192.0.2.6", 1)
	s.exec(`UPDATE identity_observations SET period=NULL WHERE host_id=$1`, unknown)
	vacated, conflict := host("192.0.2.7", 1), host("192.0.2.8", 1)
	s.exec(`UPDATE hosts SET ip_vacated=true WHERE id=$1`, vacated)
	s.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, conflict, storedOtherMAC)
	recent := host("192.0.2.9", 35)
	s.completedStage("192.0.2.9", stageOSDetection)
	// The OS comes last, so everything before it has to be answered or tried.
	for _, id := range []uuid.UUID{due, expired, unknown, recent} {
		s.namedPort(id)
	}
	s.completedStage("192.0.2.8", stagePortExpansion)

	for id, want := range map[uuid.UUID]string{
		manual: stagePortExpansion, confirmed: stagePortExpansion, current: stagePortExpansion,
		due: stageOSDetection, expired: stageOSDetection, unknown: stageOSDetection, conflict: stageOSDetection,
		vacated: stageSkip, recent: stageSkip,
	} {
		got, err := svc.EvaluateHostByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, got.Stage, got.Reason)
		if id == due {
			assert.Contains(t, got.Reason, "renewal")
		}
	}

	hint := &recordFamily{}
	svc.portListResolver = hint
	for id, family := range map[uuid.UUID]string{due: "Linux", expired: ""} {
		_, err := svc.EvaluateHostByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, family, hint.family)
	}
	svc.portListResolver = nil
	// The renewal point follows a configured observation window.
	short := db.NewSmartScanRepository(s.db.WithObservationMaxAge(25 * 24 * time.Hour))
	facts, err := short.Knowledge(ctx, []uuid.UUID{current, manual})
	require.NoError(t, err)
	assert.True(t, facts[current].OSDue)
	assert.False(t, facts[manual].OSDue)

	want := []uuid.UUID{due, expired, unknown, conflict}
	counts, err := svc.GetSuggestions(ctx, network)
	require.NoError(t, err)
	require.Equal(t, len(want), counts.NoOSInfo.Count)
	ids, err := s.hosts.ListHostIDs(ctx, &db.HostFilters{Network: network, Expr: &db.FilterExpr{
		Field: "smart_gap", Cmp: "is", Value: db.SmartGapNoOSInfo}}, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, want, ids)
	queue := func(f BatchFilter) []uuid.UUID {
		t.Helper()
		f.NetworkCIDR = network
		var queued []uuid.UUID
		create := func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			queued = append(queued, in.TargetHostIDs[in.Targets[0]])
			return &db.Scan{ID: uuid.New()}, nil
		}
		svc.scanRepo = &mockSmartScanRepo{createScanFn: create}
		result, err := svc.QueueBatch(ctx, f)
		require.NoError(t, err)
		assert.Equal(t, len(queued), result.Queued)
		return queued
	}
	assert.ElementsMatch(t, want, queue(BatchFilter{Stage: stageOSDetection}))
	assert.ElementsMatch(t, []uuid.UUID{current, due}, queue(BatchFilter{OSFamily: "linux"}))
	assert.ElementsMatch(t, []uuid.UUID{manual, confirmed}, queue(BatchFilter{OSFamily: "windows"}))
	schedule := BatchFilter{Source: db.ScanSourceScheduled, ScoreThreshold: 25}
	assert.Empty(t, queue(schedule), "each fixture already has a known device type")
	schedule.FillGaps = true
	s.exec(`UPDATE hosts SET exclude_scheduled_scans=true WHERE id=$1`, expired)
	assert.ElementsMatch(t, []uuid.UUID{due, unknown, conflict}, queue(schedule))

	// An expired detection or unknown period supplies no profile hint.
	repo := db.NewSchedulerRepository(s.db)
	scheduled, err := repo.HostsForScheduledScan(ctx, db.ScheduledScanFilter{Networks: []string{network}})
	require.NoError(t, err)
	hints := map[uuid.UUID]string{}
	for _, h := range scheduled {
		if h.OSFamily != nil {
			hints[h.ID] = *h.OSFamily
		}
	}
	assert.Equal(t, "Windows", hints[manual])
	assert.Equal(t, "Linux", hints[current])
	assert.Empty(t, hints[unknown])
	selected, err := repo.HostsForScheduledScan(ctx, db.ScheduledScanFilter{OSFamily: []string{"windows"}})
	require.NoError(t, err)
	assert.Len(t, selected, 2, "only operator answers qualify for Windows")
}

// A schedule without a threshold of its own also takes a well-known host whose
// device type is still open, until an identification scan has run.
func TestScheduledSmartScanIdentifiesKnownHosts(t *testing.T) {
	s := newStoredInventory(t)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	threshold := 100
	host := func(ip, set string) uuid.UUID {
		id := s.host(ip)
		s.exec(`UPDATE hosts SET hostname='desk.example.com', hostname_source='manual',
			`+set+` WHERE id=$1`, id)
		s.exec(`INSERT INTO identity_observations(host_id,address,observed_mac,period,source,state,evidence,observed_at)
			SELECT id,ip_address,mac_address,address_period(ip_address),'host-os','',
				'[{"signal":"os","family":"Linux","name":"Test OS","accuracy":93}]', now() FROM hosts WHERE id=$1`, id)
		for _, stage := range []string{stagePortExpansion, stageServiceScan} {
			s.completedStage(ip, stage)
		}
		// A real regular scan with no open ports gives even an unidentified host
		// enough service knowledge to exercise the FillGaps branch.
		s.completeCoverageScan(id, stagePortExpansion, db.RegularPortScanMinPorts)
		stored, err := s.hosts.GetHost(t.Context(), id)
		require.NoError(t, err)
		require.Positive(t, stored.KnowledgeScore)
		threshold = min(threshold, stored.KnowledgeScore)
		return id
	}
	open := host("192.0.2.1", "device_type='unknown', device_type_source=NULL")
	uncertain := host("192.0.2.2", "device_type='server', device_type_source='inferred', device_type_confidence=49")
	host("192.0.2.3", "device_type='server', device_type_source='inferred', device_type_confidence=50")
	host("192.0.2.4", "device_type='unknown', device_type_source='manual'")
	host("192.0.2.5", "device_type='unknown', device_type_source=NULL, exclude_scheduled_scans=true")
	tried := host("192.0.2.6", "device_type='unknown', device_type_source=NULL")
	router := host("192.0.2.7", "device_type='router', device_type_source='inferred', device_type_confidence=95")
	manualRouter := host("192.0.2.8", "device_type='router', device_type_source='manual', device_type_confidence=95")
	host("192.0.2.9", "device_type='router', device_type_confidence=95, exclude_scheduled_scans=true")
	s.completedStage("192.0.2.6", stageDeviceIdentification)
	queue := func(fillGaps bool) (map[uuid.UUID]string, *BatchResult) {
		t.Helper()
		queued := make(map[uuid.UUID]string)
		svc.scanRepo = &mockSmartScanRepo{createScanFn: func(
			_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			queued[in.TargetHostIDs[in.Targets[0]]] = in.Ports
			return &db.Scan{ID: uuid.New()}, nil
		}}
		result, err := svc.QueueBatch(t.Context(), BatchFilter{
			NetworkCIDR: "192.0.2.0/24", Source: db.ScanSourceScheduled, ScoreThreshold: threshold, FillGaps: fillGaps,
		})
		require.NoError(t, err)
		return queued, result
	}
	queued, _ := queue(false)
	assert.Empty(t, queued, "an explicit threshold stays strict")
	queued, result := queue(true)
	assert.Len(t, queued, 4)
	assert.Equal(t, "10001", queued[manualRouter])
	assert.Equal(t, "10001", queued[router])
	assert.Contains(t, queued[open], "6443")
	assert.Contains(t, queued, uncertain)
	assert.NotContains(t, queued, tried)
	assert.Equal(t, 2, result.Excluded, "both hosts left out of scheduled scans are counted")
}

// Compare the planner, default batch filter and SQL exclusion count over
// the same hosts. No job is submitted.
func TestRouterIdentificationScope(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	for i, tc := range []struct {
		name, vendor, sighting, source string
		confidence                     int
		want                           string
	}{
		{"Ubiquiti", "Ubiquiti Networks Inc.", "", "inferred", 95, "udp"},
		{"other vendor", "MikroTik", "", "inferred", 95, ""},
		{"other adapter", "Ubiquiti", "Cisco Systems", "inferred", 95, ""},
		{"current adapter", "Cisco", "UBIQUITI, Inc.", "inferred", 95, "udp"},
		{"different word", "NotUbiquiti", "", "inferred", 95, ""},
		{"no vendor", "", "", "inferred", 95, "udp"},
		{"unknown", " Unknown ", "", "inferred", 95, "udp"},
		{"randomized MAC", oui.RandomizedLabel, "", "inferred", 95, "udp"},
		{"manual", "Ubiquiti", "", "manual", 95, "udp"},
		{"confirmed", "Ubiquiti", "", "confirmed", 95, "udp"},
		{"low confidence", "Cisco", "", "inferred", 49, "syn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := s.host(ip)
			s.exec(`UPDATE hosts SET device_type='router', device_type_source=$2, device_type_confidence=$3,
				vendor=NULLIF($4,''), os_family='Linux', os_source='manual',
				exclude_scheduled_scans=true WHERE id=$1`, id, tc.source, tc.confidence, tc.vendor)
			if tc.vendor == "" {
				s.exec(`UPDATE hosts SET mac_address=NULL WHERE id=$1`, id)
			}
			if tc.sighting != "" {
				s.exec(`SELECT record_adapter_sighting(ip_address, mac_address, $2, now(), NULL)
					FROM hosts WHERE id=$1`, id, tc.sighting)
			}
			h, err := s.hosts.GetHost(ctx, id)
			require.NoError(t, err)
			hosts := []*db.Host{h}
			plan, err := svc.plan(ctx, hosts)
			require.NoError(t, err)
			require.Positive(t, h.KnowledgeScore)
			filter := BatchFilter{FillGaps: true, ScoreThreshold: h.KnowledgeScore, Stage: stageDeviceIdentification}
			assert.Equal(t, tc.want != "", len(plan.applyKnowledgeFilter(hosts, filter)) == 1, "Go batch")
			stage := plan.evaluateBatchHost(ctx, h, nil, filter)
			assert.Equal(t, tc.want, stage.ScanType, "direct stage")
			skips, err := s.hosts.BatchSkips(ctx, db.HostFilters{
				Network: ip, ScheduledScan: true, FillGaps: true,
			}, filter.ScoreThreshold, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want != "", len(skips) == 1, "SQL exclusions")
		})
	}
}

func TestDeviceIdentificationTimingHistory(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, profiles.NewManager(s.db), stubEnqueuer{}, discardLogger())
	hosts := db.NewHostRepository(s.db)
	host, err := hosts.GetHost(ctx, s.host("192.0.2.17"))
	require.NoError(t, err)
	id, err := svc.createAndQueueScan(ctx, host, svc.stageDeviceIdentification(ctx), db.ScanSourceScheduled)
	require.NoError(t, err)
	scans := db.NewScanRepository(s.db)
	job, err := scans.GetScan(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, job.ProfileID)
	assert.Equal(t, db.DeviceIdentificationProfileID, *job.ProfileID)
	require.NotNil(t, job.RunOptions)
	assert.Equal(t, "normal", job.RunOptions.Timing)
	assert.Equal(t, 10, job.RunOptions.MaxRatePPS)
	assert.True(t, job.RunOptions.ServiceDetection)

	// Simulate a long service scan. History keeps the sample, but it cannot
	// establish that the host answers ordinary port scans slowly.
	require.NoError(t, scans.StartScan(ctx, id))
	require.NoError(t, db.NewScanJobRepository(s.db).RecordHostTiming(ctx, id, host.ID, 122000, 84))
	require.NoError(t, scans.CompleteScan(ctx, id))
	history, _, err := hosts.GetHostScans(ctx, host.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, intPtr(122000), history[0].HostDurationMs)
	assert.Equal(t, intPtr(84), history[0].HostPortCount)
	after, err := hosts.GetHost(ctx, host.ID)
	require.NoError(t, err)
	assert.False(t, after.SlowScan)
	assert.Nil(t, after.ScanDurationMs)
}

func TestSmartScanPortEvidence(t *testing.T) {
	s := newStoredInventory(t)
	id := s.host("192.0.2.10")
	at := time.Now().Add(-time.Hour)
	s.port(id, "open", at)
	s.exec(`INSERT INTO port_banners(host_id,port,protocol,service,origin)
		SELECT id,$2,'tcp','http',ROW(ip_address,mac_address,$3,address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$1`, id, storedPort, at)
	check := func(open, identified bool) {
		t.Helper()
		got, err := db.NewSmartScanRepository(s.db).Knowledge(t.Context(), []uuid.UUID{id})
		require.NoError(t, err)
		assert.Equal(t, open, got[id].HasOpenPorts)
		assert.Equal(t, identified, got[id].HasServices)
	}
	check(true, true)
	s.exec(`UPDATE port_banners SET origin.observed_at=now()-interval '31 days'`)
	check(true, false)
	s.exec(`UPDATE address_ports SET observed_at=now()-interval '31 days'`)
	check(false, false)
	s.exec(`UPDATE port_banners SET origin.observed_at=$1`, at)
	s.port(id, "closed", time.Now())
	check(false, false)
}

// namedPort opens a port whose service has been identified.
func (s *storedInventory) namedPort(id uuid.UUID) {
	s.port(id, "open", time.Now())
	s.exec(`INSERT INTO port_banners(host_id,port,service,origin)
		SELECT id,$2,'http',ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$1`, id, storedPort)
}

func (s *storedInventory) completedStage(ip, stage string) {
	s.exec(`INSERT INTO scan_jobs(status,created_at,started_at,completed_at,smart_stage,stage_variant,
		stage_address,address_period,execution_details)
		VALUES('completed',now(),now(),now(),$2,CASE WHEN $2='device_identification' THEN 'full' END,
			$1::inet,address_period($1::inet),jsonb_build_object('ports',$3::text))`,
		ip, stage, devicetype.IdentificationPortSpec())
}

func TestSmartScanOSUsesKnownOpenTCPPorts(t *testing.T) {
	s := newStoredInventory(t)
	id := s.host("192.0.2.10")
	s.exec(`UPDATE hosts SET custom_name='fixture', device_type='server', device_type_source='inferred',
		device_type_confidence=95 WHERE id=$1`, id)
	s.osProbePorts(id, "closed")
	s.namedPort(id)
	s.completeCoverageScan(id, "", db.RegularPortScanMinPorts)

	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	check := func(t *testing.T) {
		t.Helper()
		got := s.nextStage(svc, id)
		require.Equal(t, stageOSDetection, got.Stage)
		port := strconv.Itoa(storedPort)
		ports := strings.Split(strings.ReplaceAll(got.Ports, "T:", ""), ",")
		assert.Contains(t, ports, port, "OS detection needs a currently open TCP port")
		assert.Equal(t, 1, strings.Count(got.Ports, port))
	}
	t.Run("built-in fallback", check)
	svc.WithPortListResolver(NewPortListResolver(s.db, discardLogger()))
	t.Run("fleet augmentation", check)
	s.exec(`UPDATE settings SET value='"1-1024"' WHERE key='smartscan.os_detection.ports'`)
	t.Run("configured range", check)
	s.exec(`UPDATE settings SET value='"T:22,U:161"' WHERE key='smartscan.os_detection.ports'`)
	t.Run("configured protocol selectors", func(t *testing.T) {
		stage := s.nextStage(svc, id)
		require.Equal(t, stageOSDetection, stage.Stage)
		assert.Equal(t, "T:22,U:161,T:"+strconv.Itoa(storedPort), stage.Ports)
	})
}
