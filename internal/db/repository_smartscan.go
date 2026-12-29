// Package db provides typed repository for the smart scan planner's queries.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/google/uuid"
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
	var c SmartScanSuggestionCounts
	args := &sqlArgs{values: []any{networkCIDR}}
	knowledge := scanKnowledgeSQL(args, r.db.evidenceWindow(time.Now()), nil)
	// The conditions are compile-time constants and the network is bound.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	row := r.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE `+smartNoOSInfoSQL+`)   AS no_os_info,
			COUNT(*) FILTER (WHERE `+smartNoPortsSQL+`)    AS no_ports,
			COUNT(*) FILTER (WHERE `+smartNoServicesSQL+`) AS no_services,
			COUNT(*) FILTER (WHERE `+smartStaleSQL+`)      AS stale,
			COUNT(*) FILTER (WHERE knowledge_score >= 80)  AS well_known,
			COUNT(*)                                       AS total
		FROM (`+knowledge+`) h
		WHERE NULLIF($1::text, '') IS NULL OR h.ip_address <<= NULLIF($1::text, '')::inet
	`, args.values...)
	if err := row.Scan(&c.NoOSInfo, &c.NoPorts, &c.NoServices, &c.Stale, &c.WellKnown, &c.Total); err != nil {
		return SmartScanSuggestionCounts{}, fmt.Errorf("failed to query suggestion counts: %w", err)
	}
	return c, nil
}

// UpHostsByOSFamily returns the number of hosts that are up per OS family,
// largest first. Hosts with no OS family are left out.
func (r *SmartScanRepository) UpHostsByOSFamily(ctx context.Context) ([]OSFamilyCount, error) {
	window := r.db.evidenceWindow(time.Now())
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
		WHERE sj.source = $1
		  AND sj.execution_details->'scan_targets' @> jsonb_build_array($2::text)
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

// SmartScanStageTaken reports whether the smart scan named name (one host and
// stage) needs no new auto-progression run because a scan of that name:
//   - is running, or pending and queued, whatever its source; or
//   - was created at or after since, whatever its source, and completed, or
//     failed for a reason a rerun would likely hit again.
//
// A stage that ran and left the gap open would only find the same again,
// whoever queued it: a batch, a schedule, a user or auto-progression. The
// post-scan evaluation runs after the scan has completed, so a completed
// scan must count here or the stage is re-queued right after it ran (#1292).
//
// A pending row that was never queued (its enqueue failed) does not count:
// no worker will ever pick it up. Nor do scans that failed because the
// server restarted under them or that could not be queued: those never got
// to run, so they say nothing about the stage; the same goes for scans a
// graceful shutdown killed (ScanShutdownMessage) or that the dispatcher
// failed for never being queued (UnqueuedScanMessage). A device identification
// timeout is also inconclusive, but likely to happen again: it counts for a day.
func (r *SmartScanRepository) SmartScanStageTaken(ctx context.Context, name string, since time.Time) (bool, error) {
	var taken bool
	query, args := smartScanStageQuery(name, since)
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&taken)
	if err != nil {
		return false, fmt.Errorf("failed to check smart scan stage: %w", err)
	}
	return taken, nil
}

const activeStageSQL = "sj.status = 'running' OR (sj.status = 'pending' AND sj.queued_at IS NOT NULL)"

func smartScanStageQuery(name string, since time.Time) (query string, values []any) {
	args := &sqlArgs{values: []any{name, since}}
	taken := stageTakenSQL(args, "$2", strings.HasSuffix(name, " [device_identification]"))
	return `SELECT EXISTS(
			SELECT 1 FROM scan_jobs sj
			WHERE sj.execution_details->>'name' = $1 AND ` + taken + `
		)`, args.values
}

// stageTakenSQL is shared by the per-stage queue guard and the batch
// reader. Failed jobs that never ran must not delay renewal.
func stageTakenSQL(args *sqlArgs, since string, retryTimeout bool) string {
	ignored := []string{args.add(staleJobMessage), args.add(ScanShutdownMessage),
		args.add(UnqueuedSmartScanMessage), args.add(UnqueuedScanMessage)}
	timeout := args.add("[" + string(apierrors.CodeTimeout) + "] %")
	excluded, retry := strings.Join(ignored, ", "), args.add(retryTimeout)
	return `(` + activeStageSQL + `
		OR (sj.created_at >= ` + since + `
		  AND (sj.status = 'completed'
		    OR (sj.status = 'failed' AND COALESCE(sj.error_message, '') NOT IN (` + excluded + `)
		      AND (NOT ` + retry + ` OR COALESCE(sj.error_message, '') NOT LIKE ` + timeout + `
		        OR sj.created_at >= NOW() - INTERVAL '1 day')))))`
}

// SmartScanInFlight reports whether the smart scan named name (one host and
// stage) is running, or pending and queued, whatever its source: the
// in-flight half of SmartScanStageTaken. Batch and scheduled smart scans use
// it to skip a host and stage that a scan already covers.
func (r *SmartScanRepository) SmartScanInFlight(ctx context.Context, name string) (bool, error) {
	var inFlight bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM scan_jobs sj
			WHERE sj.execution_details->>'name' = $1 AND (`+activeStageSQL+`)
		)`, name).Scan(&inFlight)
	if err != nil {
		return false, fmt.Errorf("failed to check in-flight smart scan: %w", err)
	}
	return inFlight, nil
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
