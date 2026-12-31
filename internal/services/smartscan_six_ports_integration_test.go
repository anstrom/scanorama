//go:build integration

package services

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestSmartScanExpandsOSOnlyPorts(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	svc := NewSmartScanService(s.db, nil, stubEnqueuer{}, discardLogger())

	unknown := s.host("192.0.2.10")
	confident := s.host("192.0.2.11")
	scanned := s.host("192.0.2.12")
	for _, id := range []uuid.UUID{unknown, confident, scanned} {
		s.osProbePorts(id, "open")
	}
	s.exec(`UPDATE hosts SET custom_name='fixture', device_type='server', device_type_source='inferred',
		device_type_confidence=95, os_source='manual', os_family='Linux'
		WHERE id IN ($1,$2)`, confident, scanned)
	// The only published port is from OS detection. A remote scan may
	// summarize all closed ports in its report without saving any port rows.
	job := s.completeCoverageScan(scanned, "", 1000)
	s.completeCoverageScan(unknown, db.StageServices, 1000)
	s.completeCoverageScan(unknown, "", db.RegularPortScanMinPorts-1)

	assert.Equal(t, stagePortExpansion, s.nextStage(svc, unknown).Stage, "unidentified host")
	assert.Equal(t, stagePortExpansion, s.nextStage(svc, confident).Stage, "confident device type")
	assert.Equal(t, stageServiceScan, s.nextStage(svc, scanned).Stage, "already scanned")
	s.exec("DELETE FROM scan_jobs WHERE id=$1 OR smart_stage=$2", job, stageOSDetection)
	assert.Equal(t, stagePortExpansion, s.nextStage(svc, unknown).Stage, "after OS history is pruned")
	assert.Equal(t, stageServiceScan, s.nextStage(svc, scanned).Stage, "after regular scan history is pruned")

	summary, err := svc.GetSuggestions(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, 2, summary.NoPorts.Count)
	listed, err := s.hosts.ListHostIDs(ctx, &db.HostFilters{Expr: &db.FilterExpr{
		Field: "smart_gap", Cmp: "is", Value: db.SmartGapNoPorts}}, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{unknown, confident}, listed)
	var queued []uuid.UUID
	svc.scanRepo = &mockSmartScanRepo{createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
		assert.Equal(t, stagePortExpansion, in.Smart.Stage)
		queued = append(queued, in.TargetHostIDs[in.Targets[0]])
		return &db.Scan{ID: uuid.New()}, nil
	}}
	_, err = svc.QueueBatch(ctx, BatchFilter{Stage: stagePortExpansion})
	require.NoError(t, err)
	assert.ElementsMatch(t, listed, queued)

	queued = nil
	host, err := s.hosts.GetHost(ctx, confident)
	require.NoError(t, err)
	require.Positive(t, host.KnowledgeScore)
	_, err = svc.QueueBatch(ctx, BatchFilter{HostIDs: []uuid.UUID{confident},
		Source: db.ScanSourceScheduled, ScoreThreshold: host.KnowledgeScore})
	require.NoError(t, err)
	assert.Empty(t, queued, "an explicit score threshold still applies")
	_, err = svc.QueueBatch(ctx, BatchFilter{HostIDs: []uuid.UUID{confident},
		Source: db.ScanSourceScheduled, ScoreThreshold: host.KnowledgeScore, FillGaps: true})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{confident}, queued, "the default schedule fills the regular port scan gap")

	// A completed expansion ends this gap even if it adds no open ports.
	job = s.completeCoverageScan(confident, stagePortExpansion, 1)
	assert.Equal(t, stageServiceScan, s.nextStage(svc, confident).Stage)
	s.exec(`DELETE FROM scan_jobs WHERE id=$1`, job)
	assert.Equal(t, stageServiceScan, s.nextStage(svc, confident).Stage, "after the expansion record is pruned")
}

func (s *storedInventory) completeCoverageScan(id uuid.UUID, stage string, probed int) uuid.UUID {
	s.t.Helper()
	ctx, job := s.t.Context(), uuid.New()
	host, err := s.hosts.GetHost(ctx, id)
	require.NoError(s.t, err)
	s.exec(`INSERT INTO scan_jobs(id, status, started_at, smart_stage, stage_address, address_period, source)
		SELECT $1, 'running', now(), NULLIF($3, ''), CASE WHEN $3 <> '' THEN ip_address END,
			CASE WHEN $3 <> '' THEN address_period(ip_address) END, 'remote'
		FROM hosts WHERE id=$2`, job, id, stage)
	held, err := db.NewPortScanRepository(s.db).StoreRegularScan(ctx, id, host.IPAddress.String(),
		s.began(time.Now()), nil, job, probed)
	require.NoError(s.t, err)
	require.True(s.t, held)
	require.NoError(s.t, db.NewScanRepository(s.db).CompleteScan(ctx, job))
	return job
}

// Store a completed OS scan using the structured stage fields. Its name has
// no stage marker.
func (s *storedInventory) osProbePorts(id uuid.UUID, sshState string) {
	s.t.Helper()
	s.exec(`WITH job AS (
		INSERT INTO scan_jobs(status, created_at, started_at, completed_at, smart_stage,
			stage_address, address_period, execution_details)
		SELECT 'completed', now()-interval '8 days', now()-interval '8 days', now()-interval '8 days',
			$2, ip_address, address_period(ip_address), jsonb_build_object('name','Renamed scan','ports',$3::text)
		FROM hosts WHERE id=$1 RETURNING id, completed_at
	)
	INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
	SELECT job.id,h.id,p.port,'tcp',CASE WHEN p.port=22 THEN $4 ELSE 'closed' END,job.completed_at,
		ROW(h.ip_address,h.mac_address,job.completed_at,address_period(h.ip_address))::evidence_origin
	FROM hosts h JOIN job ON true CROSS JOIN unnest(string_to_array($3, ',')::int[]) p(port)
	WHERE h.id=$1`, id, stageOSDetection, osDetectionPorts, sshState)
}
