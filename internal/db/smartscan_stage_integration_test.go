//go:build integration

package db

import (
	"context"
	"testing"
	"time"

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
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanup below needs the connection.
	t.Cleanup(func() { _ = database.Close() })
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

	name := func(stage string) string { return "Smart Scan: test-" + run + " [" + stage + "]" }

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
				error_message, execution_details, source)
			VALUES ($1, $2::text, $3::timestamptz, $4::timestamptz,
				CASE WHEN $2::text = 'pending' THEN NULL ELSE $3::timestamptz END,
				CASE WHEN $2::text IN ('completed', 'failed') THEN $3::timestamptz END,
				$5, jsonb_build_object('name', $6::text), $7)
		`, id, r.status, r.created, queuedAt, errMsg, name(r.stage), r.source)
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
		{stage: "a [device_identification", status: ScanJobStatusFailed, source: ScanSourceAuto, created: recent,
			errMsg: "[TIMEOUT] scan operation timed out"},
		{stage: "b [device_identification", status: ScanJobStatusFailed, source: ScanSourceAuto, created: dayOld,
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
		"a [device_identification":   true,  // a timeout holds the stage for a day
		"b [device_identification":   false, // and no longer, whatever the window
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
			got, err := repo.SmartScanStageTaken(ctx, name(stage), since)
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
			got, err := repo.SmartScanInFlight(ctx, name(stage))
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

		taken, err := repo.SmartScanStageTaken(ctx, name("fail-unqueued"), since)
		require.NoError(t, err)
		assert.False(t, taken, "a scan that never got queued must not block the stage")
	})
}

// A name may have several qualifying jobs. One active job is enough to
// keep the stage in flight, even if that job predates the retry window.
func TestSmartScanBatchStageHistory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewSmartScanRepository(f.db)
	const name = "Smart Scan: 192.0.2.1 [os_detection]"
	id := f.host("192.0.2.1")
	check := func(taken, active bool) {
		t.Helper()
		facts, err := repo.Knowledge(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Contains(t, facts, id)
		assert.Equal(t, taken, facts[id].OSTaken)
		assert.Equal(t, active, facts[id].OSInFlight)
		counts, err := repo.SuggestionCounts(f.ctx, "")
		require.NoError(t, err)
		assert.Equal(t, 1, counts.Total)
		assert.Equal(t, !taken, counts.NoOSInfo == 1)
	}

	f.job("completed", 240, name)
	f.job("completed", 1, "Smart Scan: 192.0.2.1 [service_scan]")
	f.job("running", 1, "Smart Scan: 192.0.2.2 [os_detection]")
	failed := f.job("failed", 1, name)
	f.exec(`UPDATE scan_jobs SET error_message = $2 WHERE id = $1`, failed, ScanShutdownMessage)
	check(false, false)
	f.job("completed", 1, name)
	f.job("completed", 2, name)
	check(true, false)
	f.job("running", 240, name)
	check(true, true)
}
