// Package db provides typed repository for the smart scan planner's queries.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// SmartScanSuggestionCounts is how many hosts fall into each knowledge gap
// the smart scan planner can act on.
type SmartScanSuggestionCounts struct {
	NoOSInfo   int
	NoPorts    int
	NoServices int
	Stale      int
	WellKnown  int
	Total      int
}

// SmartScanRepository runs the queries the smart scan planner needs beyond
// plain host and scan lookups.
type SmartScanRepository struct {
	db *DB
}

// NewSmartScanRepository creates a new SmartScanRepository.
func NewSmartScanRepository(db *DB) *SmartScanRepository {
	return &SmartScanRepository{db: db}
}

// SuggestionCounts counts hosts per knowledge gap. A non-empty networkCIDR
// restricts the counts to hosts inside it; a bare IP matches only that host.
func (r *SmartScanRepository) SuggestionCounts(
	ctx context.Context, networkCIDR string,
) (SmartScanSuggestionCounts, error) {
	_, counts, err := r.db.smartGaps(ctx, networkCIDR, r.db.evidenceWindow(InventoryTime(ctx)))
	if err != nil {
		return SmartScanSuggestionCounts{}, fmt.Errorf("failed to query suggestion counts: %w", err)
	}
	return counts, nil
}

// UpHostsByOSFamily returns the number of hosts that are up per OS family,
// largest first. Hosts with no OS family are left out.
func (r *SmartScanRepository) UpHostsByOSFamily(ctx context.Context) ([]OSFamilyCount, error) {
	window := r.db.evidenceWindow(InventoryTime(ctx))
	systems, err := r.db.operatingSystems(ctx, window, nil)
	if err != nil {
		return nil, err
	}
	params := &sqlArgs{values: []any{window.since, window.until}}
	column, err := systems.familySQL(params, "hosts.id", currentFamilySQL)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT family, COUNT(*) AS host_count
		FROM (SELECT `+column+` AS family FROM hosts `+currentOSWithin("$1", "$2")+`
			WHERE status = 'up' AND NOT ip_vacated) h
		WHERE family <> '' GROUP BY family ORDER BY host_count DESC`, params.values...)
	if err != nil {
		return nil, fmt.Errorf("failed to query OS family distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var families []OSFamilyCount
	for rows.Next() {
		var fc OSFamilyCount
		if err := rows.Scan(&fc.Family, &fc.Count); err != nil {
			return nil, fmt.Errorf("failed to scan OS family row: %w", err)
		}
		families = append(families, fc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to query OS family distribution: %w", err)
	}
	return families, nil
}

// AutoQueuedScanCount returns how many auto-sourced scan jobs created since
// the given time target hostIP.
func (r *SmartScanRepository) AutoQueuedScanCount(ctx context.Context, hostIP string, since time.Time) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM scan_jobs sj
		WHERE sj.source = $1 AND sj.smart_stage IS NOT NULL
		  AND sj.stage_address = $2::inet AND sj.address_period = address_period($2::inet)
		  AND sj.created_at >= $3
	`, ScanSourceAuto, hostIP, since).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count auto-queued scans: %w", err)
	}
	return count, nil
}

// UnqueuedSmartScanMessage is the error_message of a smart scan whose row was
// created but which could not be queued or started.
const UnqueuedSmartScanMessage = "smart scan could not be queued"

const activeStageSQL = "sj.status = 'running' OR (sj.status = 'pending' AND sj.queued_at IS NOT NULL)"

// Failed jobs that never ran supply no evidence. A full identification
// timeout backs off for one day, even when the normal retry window is longer.
// A service scan stops counting once a port it couldn't have seen is open.
const stageHistorySQL = `
	SELECT sj.stage_address, sj.address_period, sj.smart_stage, COALESCE(sj.stage_variant,'') AS variant,
		COALESCE(sj.stage_ports,'') AS ports, COALESCE(sj.created_at,sj.started_at,$1) AS created_at,
		(` + activeStageSQL + `) AS active
	FROM scan_jobs sj
	WHERE sj.smart_stage IS NOT NULL AND (` + activeStageSQL + `
		OR (sj.created_at >= $1 AND (sj.status='completed' OR
			(sj.status='failed' AND COALESCE(sj.error_message,'') <> ALL($2::text[])
			AND (sj.stage_variant IS DISTINCT FROM 'full' OR COALESCE(sj.error_message,'') NOT LIKE $3
				OR sj.created_at >= $4)))
			AND NOT (sj.smart_stage = '` + StageServices + `' AND ` + openedSinceSQL + `)))`

// openedSinceSQL holds when a port was first seen open after the scan ended,
// or first seen open again since it was last found closed. Only recorded
// sightings count, never a missing history. Retained rows keep reopened_at
// separately from first_open_at (with COALESCE falling back to first_open_at
// for pre-017 retained rows where reopened_at is NULL).
const openedSinceSQL = `EXISTS (
	SELECT FROM current_ports p
	WHERE p.ip_address = sj.stage_address AND p.period = sj.address_period AND p.state = 'open'
	  AND (SELECT MIN(CASE
			WHEN p.closed_at IS NULL THEN o.first_open_at
			ELSE COALESCE(o.reopened_at, o.first_open_at)
		END) FROM port_observations o
		WHERE o.host_id = p.host_id AND o.port = p.port AND o.protocol = p.transport
		  AND (p.closed_at IS NULL OR COALESCE(o.reopened_at, o.first_open_at) > p.closed_at)
	  ) > COALESCE(sj.completed_at, sj.created_at))`

func historyArgs(since, now time.Time) []any {
	return []any{since, pq.Array([]string{staleJobMessage, ScanShutdownMessage,
		UnqueuedSmartScanMessage, UnqueuedScanMessage}),
		"[" + string(apierrors.CodeTimeout) + "] %", now.Add(-24 * time.Hour)}
}

func readStageHistory(ctx context.Context, tx *sql.Tx, hosts map[uuid.UUID]*scanHost, now time.Time) error {
	args := historyArgs(now.Add(-IdentificationRetryInterval), now)
	args = append(args, pq.Array(slices.Collect(maps.Keys(hosts))))
	rows, err := tx.QueryContext(ctx, `SELECT h.id, j.smart_stage, j.variant, j.ports, j.created_at, j.active
		FROM hosts h JOIN (`+stageHistorySQL+`) j
		ON j.stage_address=h.ip_address AND j.address_period=address_period(h.ip_address)
		WHERE h.id=ANY($5::uuid[]) AND NOT h.ip_vacated`, args...)
	if err != nil {
		return sanitizeDBError("read stage history", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var a StageAttempt
		if err := rows.Scan(&id, &a.Stage, &a.Variant, &a.Ports, &a.At, &a.Active); err != nil {
			return sanitizeDBError("read stage attempt", err)
		}
		hosts[id].History = append(hosts[id].History, a)
	}
	return sanitizeDBError("read stage history", rows.Err())
}

// SmartScanStageTaken rechecks the current stage under the queue lock.
// The same port coverage rule applies to auto-progression and planning.
func (r *SmartScanRepository) SmartScanStageTaken(ctx context.Context, key StageKey, since time.Time) (bool, error) {
	args := append(historyArgs(since, time.Now()), key.Address, key.Period, key.Stage)
	rows, err := r.db.QueryContext(ctx, stageHistorySQL+`
		AND sj.stage_address=$5 AND sj.address_period=$6 AND sj.smart_stage=$7`, args...)
	if err != nil {
		return false, fmt.Errorf("check smart scan stage: %w", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var a StageAttempt
		if err := rows.Scan(&key.Address, &key.Period, &a.Stage, &a.Variant, &a.Ports, &a.At, &a.Active); err != nil {
			return false, fmt.Errorf("read smart scan stage: %w", err)
		}
		if a.Active || key.Stage != StageIdentify || a.Variant == key.Variant && a.covers(key.Variant) {
			return true, nil
		}
	}
	return false, rows.Err()
}

const sameStageSQL = "sj.stage_address=$1 AND sj.address_period=$2 AND sj.smart_stage=$3"

func (r *SmartScanRepository) SmartScanInFlight(ctx context.Context, key StageKey) (bool, error) {
	var active bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT FROM scan_jobs sj WHERE `+sameStageSQL+` AND (`+activeStageSQL+`)
	)`, key.Address, key.Period, key.Stage).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check in-flight smart scan: %w", err)
	}
	return active, nil
}

// FailUnqueuedScan marks the scan failed with UnqueuedSmartScanMessage if it
// is still pending and was never queued, so a row whose enqueue or start
// failed does not sit pending forever. A scan that did get queued is left
// alone: the dispatcher will still run it.
func (r *SmartScanRepository) FailUnqueuedScan(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE scan_jobs
		SET status = 'failed', started_at = NOW(), completed_at = NOW(), error_message = $2
		WHERE id = $1 AND status = 'pending' AND queued_at IS NULL
	`, id, UnqueuedSmartScanMessage)
	if err != nil {
		return fmt.Errorf("failed to mark unqueued smart scan failed: %w", err)
	}
	return nil
}

// HostFullTCPTiming summarizes the latest completed scan timing and current
// TCP port-state counts used to decide whether a host is fast and responsive
// enough for a full 1-65535 TCP scan.
type HostFullTCPTiming struct {
	HasTiming     bool
	Slow          bool
	PortCount     int
	DurationMs    int
	MsPerPort     float64
	OpenCount     int
	ClosedCount   int
	FilteredCount int
}

// HostFullTCPTiming loads the host's latest scan timing sample and current TCP
// port-state breakdown. Missing timing data or rows without a known port count
// return HasTiming=false with a nil error.
func (r *SmartScanRepository) HostFullTCPTiming(
	ctx context.Context, hostID uuid.UUID,
) (HostFullTCPTiming, error) {
	var (
		portCount sql.NullInt64
		duration  sql.NullInt64
		msPerPort sql.NullFloat64
		slow      sql.NullBool
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT port_count, duration_ms, ms_per_port, slow
		FROM latest_host_scan_timing
		WHERE host_id = $1
	`, hostID).Scan(&portCount, &duration, &msPerPort, &slow)
	if errors.Is(err, sql.ErrNoRows) {
		return HostFullTCPTiming{}, nil
	}
	if err != nil {
		return HostFullTCPTiming{}, fmt.Errorf("failed to query host scan timing: %w", err)
	}
	if !portCount.Valid || !msPerPort.Valid || !slow.Valid {
		return HostFullTCPTiming{}, nil
	}

	out := HostFullTCPTiming{
		HasTiming:  true,
		Slow:       slow.Bool,
		PortCount:  int(portCount.Int64),
		DurationMs: int(duration.Int64),
		MsPerPort:  msPerPort.Float64,
	}

	err = r.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE state = 'open')     AS open_count,
			COUNT(*) FILTER (WHERE state = 'closed')   AS closed_count,
			COUNT(*) FILTER (WHERE state = 'filtered') AS filtered_count
		FROM `+currentPortScans+` cps
		WHERE cps.host_id = $1 AND cps.protocol = 'tcp'
	`, hostID).Scan(&out.OpenCount, &out.ClosedCount, &out.FilteredCount)
	if err != nil {
		return HostFullTCPTiming{}, fmt.Errorf("failed to query host TCP port states: %w", err)
	}
	return out, nil
}
