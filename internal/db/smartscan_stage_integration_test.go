//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSmartScanStageTaken checks which earlier scans of a host and stage stop
// auto-progression from queuing it again: a running or queued one, and one
// created within the window that completed or failed for a reason other than
// a restart or a failed enqueue, whatever its source.
func TestSmartScanStageTaken(t *testing.T) {
	database := newMigratedDatabase(t)

	ctx := context.Background()
	repo := NewSmartScanRepository(database)

	// A run-unique stage keeps the names apart from any other rows.
	run := uuid.New().String()[:8]
	since := time.Now().Add(-26 * time.Hour)
	var ids []uuid.UUID
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM scan_jobs WHERE id = ANY($1::uuid[])`, pq.Array(ids))
	})

	periods := map[string]int64{}
	nextPeriod := int64(10)
	key := func(stage string) StageKey {
		switch stage {
		case "recent-timeout":
			return StageKey{Address: "192.0.2.1", Stage: StageIdentify, Variant: VariantFull, Period: 1}
		case "older-timeout":
			return StageKey{Address: "192.0.2.1", Stage: StageIdentify, Variant: VariantFull, Period: 2}
		case StageOS:
			return StageKey{Address: "192.0.2.1", Stage: StageOS, Period: 0}
		}
		period, ok := periods[stage]
		if !ok {
			period = nextPeriod
			nextPeriod++
			periods[stage] = period
		}
		return StageKey{Address: "192.0.2.1", Stage: StagePorts, Period: period}
	}
	type row struct {
		stage, status, source string
		created               time.Time
		queued                bool
		errMsg                string
	}
	insert := func(r row) uuid.UUID {
		id := uuid.New()
		ids = append(ids, id)
		var queuedAt, errMsg any
		if r.queued {
			queuedAt = r.created
		}
		if r.errMsg != "" {
			errMsg = r.errMsg
		}
		_, err := database.ExecContext(ctx, `
			INSERT INTO scan_jobs (id, status, created_at, queued_at, started_at, completed_at,
				error_message, execution_details, source, smart_stage, stage_variant, stage_address, address_period)
			VALUES ($1, $2::text, $3::timestamptz, $4::timestamptz,
				CASE WHEN $2::text = 'pending' THEN NULL ELSE $3::timestamptz END,
				CASE WHEN $2::text IN ('completed', 'failed') THEN $3::timestamptz END,
				$5, jsonb_build_object('name', $6::text,'ports',$12::text), $7, $8, $9, $10, $11)
		`, id, r.status, r.created, queuedAt, errMsg, run, r.source,
			key(r.stage).Stage, key(r.stage).Variant, key(r.stage).Address, key(r.stage).Period,
			devicetype.IdentificationPortSpec())
		require.NoError(t, err)
		return id
	}
	old := time.Now().Add(-48 * time.Hour)
	dayOld := time.Now().Add(-25 * time.Hour)
	recent := time.Now().Add(-time.Minute)

	for _, r := range []row{
		{stage: "pending-queued-api", status: ScanJobStatusPending, source: ScanSourceAPI, created: old, queued: true},
		{stage: "pending-unqueued-auto", status: ScanJobStatusPending, source: ScanSourceAuto, created: recent},
		{stage: "running-auto", status: ScanJobStatusRunning, source: ScanSourceAuto, created: old},
		{stage: "done-auto-recent", status: ScanJobStatusCompleted, source: ScanSourceAuto, created: recent},
		{stage: "failed-auto-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: "no usable scan results"},
		{stage: "recent-timeout", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: "[TIMEOUT] scan operation timed out"},
		{stage: "older-timeout", status: ScanJobStatusFailed, source: ScanSourceAuto, created: dayOld,
			errMsg: "[TIMEOUT] scan operation timed out"},
		{stage: "os_detection", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: "[TIMEOUT] scan operation timed out"},
		// StopScan leaves error_message NULL for a user-stopped running scan;
		// that still counts as a run of the stage.
		{stage: "failed-null-msg-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent},
		{stage: "failed-shutdown-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: ScanShutdownMessage},
		{stage: "failed-restart-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: staleJobMessage},
		{stage: "failed-unqueued-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: UnqueuedSmartScanMessage},
		{stage: "failed-swept-recent", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: UnqueuedScanMessage},
		{stage: "done-auto-old", status: ScanJobStatusCompleted, source: ScanSourceAuto, created: old},
		{stage: "done-api-recent", status: ScanJobStatusCompleted, source: ScanSourceAPI, created: recent},
		{stage: "done-scheduled-recent", status: ScanJobStatusCompleted, source: ScanSourceScheduled, created: recent},
		{stage: "done-api-old", status: ScanJobStatusCompleted, source: ScanSourceAPI, created: old},
		{stage: "failed-api-shutdown-recent", status: ScanJobStatusFailed, source: ScanSourceAPI, created: recent,
			errMsg: ScanShutdownMessage},
	} {
		insert(r)
	}

	for stage, want := range map[string]bool{
		"pending-queued-api":         true,
		"pending-unqueued-auto":      false,
		"running-auto":               true,
		"done-auto-recent":           true,
		"failed-auto-recent":         true,
		"recent-timeout":             true,  // a timeout holds the stage for a day
		"older-timeout":              false, // and no longer, whatever the window
		"os_detection":               true,
		"failed-null-msg-recent":     true,
		"failed-shutdown-recent":     false,
		"failed-restart-recent":      false,
		"failed-unqueued-recent":     false,
		"failed-swept-recent":        false,
		"done-auto-old":              false,
		"done-api-recent":            true,
		"done-scheduled-recent":      true,
		"done-api-old":               false,
		"failed-api-shutdown-recent": false,
		"never-queued":               false,
	} {
		t.Run(stage, func(t *testing.T) {
			got, err := repo.SmartScanStageTaken(ctx, key(stage), since)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	// SmartScanInFlight counts only a running or queued scan, of any source.
	for stage, want := range map[string]bool{
		"pending-queued-api":    true,
		"pending-unqueued-auto": false,
		"running-auto":          true,
		"done-auto-recent":      false,
		"failed-auto-recent":    false,
		"never-queued":          false,
	} {
		t.Run("in-flight/"+stage, func(t *testing.T) {
			got, err := repo.SmartScanInFlight(ctx, key(stage))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	t.Run("FailUnqueuedScan", func(t *testing.T) {
		unqueued := insert(row{stage: "fail-unqueued", status: ScanJobStatusPending,
			source: ScanSourceAuto, created: recent})
		queued := insert(row{stage: "fail-queued", status: ScanJobStatusPending,
			source: ScanSourceAuto, created: recent, queued: true})
		require.NoError(t, repo.FailUnqueuedScan(ctx, unqueued))
		require.NoError(t, repo.FailUnqueuedScan(ctx, queued))

		var status, msg string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT status, COALESCE(error_message, '') FROM scan_jobs WHERE id = $1`, unqueued).Scan(&status, &msg))
		assert.Equal(t, ScanJobStatusFailed, status)
		assert.Equal(t, UnqueuedSmartScanMessage, msg)
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT status FROM scan_jobs WHERE id = $1`, queued).Scan(&status))
		assert.Equal(t, ScanJobStatusPending, status, "a queued scan must be left for the dispatcher")

		taken, err := repo.SmartScanStageTaken(ctx, key("fail-unqueued"), since)
		require.NoError(t, err)
		assert.False(t, taken, "a scan that never got queued must not block the stage")
	})
}

// A name may have several qualifying jobs. One active job is enough to
// keep the stage in flight, even if that job predates the retry window.
func TestSmartScanBatchStageHistory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewSmartScanRepository(f.db)
	job := func(status string, hours int) uuid.UUID {
		id := f.job(status, hours, "renamed")
		f.exec("UPDATE scan_jobs SET smart_stage='os_detection',stage_address='192.0.2.1',address_period=0 WHERE id=$1",
			id)
		return id
	}
	id := f.host("192.0.2.1")
	f.exec("UPDATE hosts SET custom_name='fixture', device_type='server', device_type_source='manual' WHERE id=$1", id)
	f.exec(`INSERT INTO scan_jobs(status,created_at,started_at,completed_at,smart_stage,stage_address,address_period)
		VALUES('completed',now(),now(),now(),'port_expansion','192.0.2.1',0)`)
	check := func(taken, active bool) {
		t.Helper()
		facts, err := repo.Knowledge(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Contains(t, facts, id)
		at, running := facts[id].History.Last(StageOS, "")
		assert.Equal(t, taken, running || !at.IsZero())
		assert.Equal(t, active, running)
		counts, err := repo.SuggestionCounts(f.ctx, "")
		require.NoError(t, err)
		assert.Equal(t, 1, counts.Total)
		assert.Equal(t, !taken, counts.NoOSInfo == 1)
	}

	job("completed", 240)
	f.job("completed", 1, "Smart Scan: 192.0.2.1 [service_scan]")
	f.job("running", 1, "Smart Scan: 192.0.2.1 [os_detection]") // display text alone cannot block
	failed := job("failed", 1)
	f.exec(`UPDATE scan_jobs SET error_message = $2 WHERE id = $1`, failed, ScanShutdownMessage)
	check(false, false)
	job("completed", 1)
	job("completed", 2)
	check(true, false)
	job("running", 240)
	check(true, true)
}

func TestPluginAttemptKey(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.41"
	f.host(ip)
	f.exec(`INSERT INTO scan_jobs(status,started_at,smart_stage,stage_variant,stage_address,address_period)
 VALUES('running',now(),'device_identification','hp.printer',$1,0)`, ip)
	repo := NewSmartScanRepository(f.db)
	refresh := NewRefreshRepository(f.db)
	since := time.Now().Add(-IdentificationRetryInterval)
	key := StageKey{Address: ip, Stage: StageIdentify, Variant: "hp.printer"}
	check := func(want bool) {
		t.Helper()
		active, err := repo.SmartScanInFlight(f.ctx, key)
		require.NoError(t, err)
		assert.Equal(t, want, active)
		taken, err := repo.SmartScanStageTaken(f.ctx, key, since)
		require.NoError(t, err)
		assert.Equal(t, want, taken)
		covered, err := refresh.StageCovered(f.ctx, key, since)
		require.NoError(t, err)
		assert.Equal(t, want, covered)
	}
	check(true)
	key.Period++
	check(false)
	key.Period = 0
	key.Variant = "ubiquiti.discovery"
	check(true)
	f.exec("UPDATE scan_jobs SET status='completed',completed_at=now() WHERE stage_address=$1", ip)
	check(false)
}
