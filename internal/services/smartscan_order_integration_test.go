//go:build integration

package services

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func (s *storedInventory) nextStage(svc *SmartScanService, id uuid.UUID) *ScanStage {
	s.t.Helper()
	stage, err := svc.EvaluateHostByID(s.t.Context(), id)
	require.NoError(s.t, err)
	return stage
}

// osFound stores an OS that source reported the given number of days ago:
// host-os for an nmap match, smb for a reply, or inventory-import.
func (s *storedInventory) osFound(id uuid.UUID, source string, days int) {
	s.t.Helper()
	s.exec(`INSERT INTO identity_observations(host_id,address,observed_mac,period,source,state,evidence,observed_at)
		SELECT id,ip_address,mac_address,address_period(ip_address),$2,'',
			CASE WHEN $2='host-os'
				THEN '[{"signal":"os","family":"Linux","name":"Test OS","accuracy":93,
					"open_and_closed_tcp":true}]'::jsonb
				ELSE '[{"signal":"os","family":"Windows","name":"Windows Server 2019","method":"smb"}]'::jsonb END,
			now() - make_interval(days => $3) FROM hosts WHERE id=$1`, id, source, days)
}

// A new host is asked for its ports and services first. The OS scan comes
// when nothing else is left.
func TestServicesFirstAndOSLast(t *testing.T) {
	s := newStoredInventory(t)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	const ip = "192.0.2.1"
	id := s.host(ip)
	assert.Equal(t, stagePortExpansion, s.nextStage(svc, id).Stage)
	s.port(id, "open", time.Now())
	assert.Equal(t, stageServiceScan, s.nextStage(svc, id).Stage)
	s.namedPort(id)
	assert.Equal(t, stageIdentityEnrichment, s.nextStage(svc, id).Stage)
	s.exec("UPDATE hosts SET custom_name='fixture' WHERE id=$1", id)
	assert.Equal(t, stageDeviceIdentification, s.nextStage(svc, id).Stage)
	s.completedStage(ip, stageDeviceIdentification)
	assert.Equal(t, stageOSDetection, s.nextStage(svc, id).Stage, "an unidentified device can still have an OS")
	s.completedStage(ip, stageOSDetection)
	got := s.nextStage(svc, id)
	assert.Equal(t, stageSkip, got.Stage)
	assert.Contains(t, got.Reason, "tried recently on ")
}

// Only a host whose OS is still open gets an automatic OS scan. The
// recommendation, its filter and the queued batch name the same hosts.
func TestAutomaticOSScanEligibility(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	host := func(ip, role string) uuid.UUID {
		id := s.host(ip)
		s.namedPort(id)
		s.exec(`UPDATE hosts SET custom_name='fixture', device_type=$2, device_type_source='manual'
			WHERE id=$1`, id, role)
		return id
	}
	printer, speaker := host("192.0.2.1", "printer"), host("192.0.2.2", "tv_media")
	server, renewal := host("192.0.2.3", "server"), host("192.0.2.4", "server")
	direct, undetermined := host("192.0.2.5", "server"), host("192.0.2.6", "unknown")
	shared := host("192.0.2.7", "server")
	s.osFound(printer, "host-os", 25)
	s.osFound(renewal, "host-os", 25)
	s.osFound(direct, "smb", 25)
	imported := host("192.0.2.8", "server")
	s.osFound(imported, "inventory-import", 25)
	both := host("192.0.2.9", "server")
	s.osFound(both, "smb", 25)
	s.osFound(both, "inventory-import", 1)
	s.exec("UPDATE hosts SET kubernetes_role='cluster_address' WHERE id=$1", shared)

	for id, want := range map[uuid.UUID]ScanStage{
		printer: {Stage: stageSkip, Reason: db.ReasonFirmware}, speaker: {Stage: stageSkip, Reason: db.ReasonFirmware},
		shared:       {Stage: stageSkip, Reason: db.ReasonSharedAddress},
		direct:       {Stage: stageSkip, Reason: db.ReasonComplete},
		both:         {Stage: stageSkip, Reason: db.ReasonComplete},
		server:       {Stage: stageOSDetection, Reason: "no current OS information"},
		renewal:      {Stage: stageOSDetection, Reason: "due for renewal"},
		undetermined: {Stage: stageOSDetection, Reason: "no current OS information"},
		imported:     {Stage: stageOSDetection, Reason: "due for renewal"},
	} {
		got := s.nextStage(svc, id)
		assert.Equal(t, want.Stage, got.Stage, got.Reason)
		assert.Contains(t, got.Reason, want.Reason)
	}

	want := []uuid.UUID{server, renewal, undetermined, imported}
	summary, err := svc.GetSuggestions(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, len(want), summary.NoOSInfo.Count)
	listed, err := s.hosts.ListHostIDs(ctx, &db.HostFilters{Expr: &db.FilterExpr{
		Field: "smart_gap", Cmp: "is", Value: db.SmartGapNoOSInfo}}, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, want, listed)

	queue := func(f BatchFilter) (queued []uuid.UUID) {
		t.Helper()
		create := func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			assert.Equal(t, stageOSDetection, in.Smart.Stage)
			queued = append(queued, in.TargetHostIDs[in.Targets[0]])
			return &db.Scan{ID: uuid.New()}, nil
		}
		svc.scanRepo = &mockSmartScanRepo{createScanFn: create}
		_, err := svc.QueueBatch(ctx, f)
		require.NoError(t, err)
		return queued
	}
	assert.ElementsMatch(t, want, queue(BatchFilter{}))
	schedule := BatchFilter{Source: db.ScanSourceScheduled, FillGaps: true, ScoreThreshold: 1}
	assert.ElementsMatch(t, want, queue(schedule))
	assert.Equal(t, []uuid.UUID{printer}, queue(BatchFilter{
		Selected: true, Stage: stageOSDetection, HostIDs: []uuid.UUID{printer}}),
		"a person can still ask for the OS scan")
}

// An identified host doesn't repeat a check that gave no answer. A port that
// opened since then is new evidence, for the planner and the queue alike.
func TestUnansweredChecksWaitForNewEvidence(t *testing.T) {
	s := newStoredInventory(t)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	const ip = "192.0.2.1"
	id := s.host(ip)
	s.exec(`UPDATE hosts SET custom_name='fixture', device_type='printer', device_type_source='manual' WHERE id=$1`, id)
	taken := func() bool {
		t.Helper()
		got, err := svc.stageTakenFn(t.Context(), db.StageKey{Address: ip, Stage: stageServiceScan,
			Period: s.nextStage(svc, id).period}, time.Now().Add(-24*time.Hour))
		require.NoError(t, err)
		return got
	}
	s.port(id, "open", time.Now().Add(-3*time.Hour))
	assert.Equal(t, stageServiceScan, s.nextStage(svc, id).Stage)
	s.completedStage(ip, stageServiceScan)
	ran := func(started, ended time.Duration) {
		t.Helper()
		now := time.Now()
		s.exec(`UPDATE scan_jobs SET created_at=$2, started_at=$2, completed_at=$3 WHERE smart_stage=$1`,
			stageServiceScan, now.Add(-started), now.Add(-ended))
	}
	ran(2*time.Hour, time.Hour)

	s.port(id, "open", time.Now())
	assert.Contains(t, s.nextStage(svc, id).Reason, "tried recently on ", "the same open port again")
	assert.True(t, taken())
	s.portState(id, 8081, "open", time.Now().Add(-90*time.Minute))
	assert.Equal(t, stageSkip, s.nextStage(svc, id).Stage, "the service scan itself found this port")
	s.portState(id, 8082, "open", time.Now())
	assert.Equal(t, stageServiceScan, s.nextStage(svc, id).Stage, "a new port")
	assert.False(t, taken())

	s.completedStage(ip, stageServiceScan)
	assert.Equal(t, stageSkip, s.nextStage(svc, id).Stage)
	ran(30*time.Minute, 20*time.Minute)
	s.exec("UPDATE port_scans SET scanned_at=now()-interval '1 hour' WHERE port=8082")
	assert.Equal(t, stageSkip, s.nextStage(svc, id).Stage)
	s.portState(id, storedPort, "closed", time.Now().Add(-10*time.Minute))
	s.portState(id, storedPort, "open", time.Now())
	assert.Equal(t, stageServiceScan, s.nextStage(svc, id).Stage, "a port that closed and opened again")

	s.completedStage(ip, stageServiceScan)
	ran(6*time.Minute, 5*time.Minute)
	s.exec("UPDATE port_scans SET scanned_at=now()-interval '9 minutes' WHERE port=$1 AND state='open'", storedPort)
	assert.Equal(t, stageSkip, s.nextStage(svc, id).Stage)
	s.portState(id, 8083, "closed", time.Now().Add(-10*time.Minute))
	s.portState(id, 8083, "open", time.Now())
	assert.Equal(t, stageServiceScan, s.nextStage(svc, id).Stage, "closed before the scan and opened after it")
}

// What one address says about the device holds for the joined ones, while
// each address keeps its own ports and services.
func TestJoinedDeviceSettlesTheOSQuestion(t *testing.T) {
	s := newStoredInventory(t)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())
	pair := func(first, second, role string) (a, b uuid.UUID) {
		t.Helper()
		a, b = s.host(first), s.host(second)
		for _, id := range []uuid.UUID{a, b} {
			s.namedPort(id)
			s.exec(`UPDATE hosts SET custom_name='fixture', device_type='server',
				device_type_source='inferred', device_type_confidence=80 WHERE id=$1`, id)
		}
		s.exec("UPDATE hosts SET device_type=$2, device_type_source='manual' WHERE id=$1", a, role)
		return a, b
	}
	printer, other := pair("192.0.2.1", "192.0.2.2", "printer")
	windows, second := pair("192.0.2.3", "192.0.2.4", "server")
	s.osFound(windows, "smb", 1)
	chosen, reporting := pair("192.0.2.5", "192.0.2.6", "server")
	s.exec("UPDATE hosts SET os_family='Linux', os_name='Debian', os_source='manual' WHERE id=$1", chosen)
	s.osFound(reporting, "smb", 1)
	weak, strong := pair("192.0.2.7", "192.0.2.8", "server")
	s.exec(`UPDATE hosts SET device_type='printer', device_type_source='inferred',
		device_type_confidence=60 WHERE id=$1`, weak)
	mine, guessed := pair("192.0.2.10", "192.0.2.11", "server")
	s.exec("UPDATE hosts SET device_type='printer', device_type_confidence=60 WHERE id=$1", guessed)
	matched := s.host("192.0.2.9")
	s.namedPort(matched)
	s.exec(`UPDATE hosts SET custom_name='fixture', device_type='server', device_type_source='manual'
		WHERE id=$1`, matched)
	s.osFound(matched, "host-os", 25)
	for _, id := range []uuid.UUID{other, second, strong, matched} {
		assert.Equal(t, stageOSDetection, s.nextStage(svc, id).Stage)
	}

	for _, ids := range [][]uuid.UUID{
		{printer, other}, {windows, second, matched}, {chosen, reporting}, {weak, strong}, {mine, guessed},
	} {
		require.NoError(t, s.hosts.JoinHosts(t.Context(), ids))
	}
	for id, reason := range map[uuid.UUID]string{
		printer: db.ReasonFirmware, other: db.ReasonFirmware, weak: db.ReasonFirmware, strong: db.ReasonFirmware,
		windows: db.ReasonComplete, second: db.ReasonComplete, matched: db.ReasonComplete,
		chosen: db.ReasonComplete, reporting: db.ReasonComplete, guessed: db.ReasonFirmware,
	} {
		assert.Equal(t, reason, s.nextStage(svc, id).Reason)
	}
	assert.Equal(t, stageOSDetection, s.nextStage(svc, mine).Stage, "a guess can't outrank the type a user set")
	summary, err := svc.GetSuggestions(t.Context(), "")
	require.NoError(t, err)
	assert.Equal(t, 1, summary.NoOSInfo.Count)

	s.exec("DELETE FROM port_banners WHERE host_id=$1", other)
	assert.Equal(t, stageServiceScan, s.nextStage(svc, other).Stage, "services belong to the address")
}

// The automatic follow-ups of a new host go through every stage, whatever its
// score is by then.
func TestAutomaticFollowUpsReachTheOSScan(t *testing.T) {
	s := newStoredInventory(t)
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger()).WithAutoProgression(0, 0)
	id := s.host("192.0.2.1")
	var stages []string
	for range 2 * AutoProgressDefaultMaxPerWindow {
		svc.ReEvaluateHosts(nil, []uuid.UUID{id}, nil)
		var stage string
		err := s.db.QueryRowContext(t.Context(),
			"SELECT smart_stage FROM scan_jobs WHERE status IN ('pending','running')").Scan(&stage)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		require.NoError(t, err)
		stages = append(stages, stage)
		s.exec(`UPDATE scan_jobs SET status='completed', started_at=now(), completed_at=now()
			WHERE status IN ('pending','running')`)
		switch stage {
		case stagePortExpansion:
			s.port(id, "open", time.Now())
		case stageServiceScan:
			s.namedPort(id)
		}
	}
	assert.Equal(t, []string{stagePortExpansion, stageServiceScan, stageIdentityEnrichment,
		stageDeviceIdentification, stageOSDetection}, stages)
}

// The port scan that measures the host's speed and the full TCP scan after it
// belong to the Smart Scan that called for them.
func TestFullTCPContinuesTheSmartScan(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger()).WithAutoProgression(0, 0)
	svc.settingsRepo = &fakeSettingsReader{bools: map[string]bool{SettingAutoFullTCP: true}}
	timing := db.HostFullTCPTiming{}
	svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) { return timing, nil }
	id := s.host("192.0.2.10")
	s.exec("UPDATE hosts SET custom_name='fixture' WHERE id=$1", id)
	s.port(id, "open", time.Now())
	last, _, err := svc.QueueSmartScan(ctx, id)
	require.NoError(t, err)

	var stages []string
	for range 8 {
		s.exec("UPDATE scan_jobs SET status='completed', started_at=created_at, completed_at=NOW() WHERE id=$1", last)
		svc.ReEvaluateHosts(nil, []uuid.UUID{id}, &last)
		var stage string
		err := s.db.QueryRowContext(ctx,
			"SELECT id, smart_stage FROM scan_jobs WHERE status='pending'").Scan(&last, &stage)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		require.NoError(t, err)
		stages = append(stages, stage)
		if stage == stageTimingSample {
			timing = fastTiming()
		}
	}
	require.GreaterOrEqual(t, len(stages), 2, stages)
	assert.Equal(t, []string{stageTimingSample, stageFullTCP}, stages[len(stages)-2:])
	var smartScans int
	require.NoError(t, s.db.QueryRowContext(ctx,
		"SELECT COUNT(DISTINCT smart_scan_id) FROM scan_jobs").Scan(&smartScans))
	assert.Equal(t, 1, smartScans)
}

// An automatic follow-up continues the Smart Scan whose scan called for it.
func TestFollowUpContinuesTheSmartScan(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger()).WithAutoProgression(0, 0)
	id := s.host("192.0.2.9")
	first, _, err := svc.QueueSmartScan(ctx, id)
	require.NoError(t, err)
	s.exec("UPDATE scan_jobs SET status='completed', started_at=created_at, completed_at=NOW() WHERE id=$1", first)
	s.port(id, "open", time.Now())
	svc.ReEvaluateHosts(nil, []uuid.UUID{id}, &first)

	var steps, smartScans int
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT smart_scan_id)
		FROM scan_jobs WHERE smart_stage IS NOT NULL`).Scan(&steps, &smartScans))
	assert.Equal(t, 2, steps)
	assert.Equal(t, 1, smartScans)
}
