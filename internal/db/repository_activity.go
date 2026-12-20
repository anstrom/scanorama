// Package db — recent activity read model for the dashboard Activity panel.
package db

import (
	"context"
	"database/sql"
	"sort"
	"time"
)

// Activity event kinds returned by ListRecentActivity.
const (
	ActivityKindScan       = "scan"
	ActivityKindDiscovery  = "discovery"
	ActivityKindHostStatus = "host_status"
)

// ActivityEvent is one entry of the recent activity history. Which fields are
// set depends on Kind:
//   - scan: ID, Status, Target, Error
//   - discovery: ID, Status, Target (the network), HostsFound, NewHosts, GoneHosts, ChangedHosts
//   - host_status: ID (the host ID), Target (its IP address), OldStatus, NewStatus
type ActivityEvent struct {
	Kind         string
	At           time.Time
	ID           string
	Status       string
	Target       string
	Error        string
	HostsFound   int
	NewHosts     int
	GoneHosts    int
	ChangedHosts int
	OldStatus    string
	NewStatus    string
}

// ActivityRepository reads recent scan, discovery and host status events
// from the tables that already record them (scan_jobs, discovery_jobs,
// host_status_events), so the history survives restarts.
type ActivityRepository struct {
	db *DB
}

// NewActivityRepository creates a new ActivityRepository.
func NewActivityRepository(db *DB) *ActivityRepository {
	return &ActivityRepository{db: db}
}

// Each source is limited separately and the merged list is cut to limit, so
// no source can push the others out before the merge.
const (
	// A scan's latest state: queued (pending with queued_at, waiting for a
	// worker), running at started_at, then completed or failed at
	// completed_at. Targets come from execution_details for host-list scans,
	// else from the linked network.
	recentScansQuery = `
		SELECT sj.id::text,
		       CASE WHEN sj.status = 'pending' THEN 'queued' ELSE COALESCE(sj.status, '') END,
		       COALESCE(sj.completed_at, sj.started_at, sj.queued_at) AS at,
		       COALESCE(
		           NULLIF(array_to_string(ARRAY(
		               SELECT jsonb_array_elements_text(sj.execution_details->'scan_targets')), ', '), ''),
		           n.cidr::text, '') AS target,
		       COALESCE(sj.error_message, '')
		FROM scan_jobs sj
		LEFT JOIN networks n ON n.id = sj.network_id
		WHERE sj.started_at IS NOT NULL
		   OR (sj.status = 'pending' AND sj.queued_at IS NOT NULL)
		ORDER BY at DESC
		LIMIT $1`

	// Discovery counts use the same rules as GetDiscoveryDiff.
	recentDiscoveriesQuery = `
		SELECT dj.id::text,
		       COALESCE(dj.status, ''),
		       COALESCE(dj.completed_at, dj.started_at) AS at,
		       dj.network::text,
		       COALESCE(dj.hosts_discovered, 0),
		       (SELECT COUNT(*) FROM host_observations o
		         WHERE o.run_id=dj.id AND o.observation_kind='discovery' AND o.created_host),
		       (SELECT COUNT(*) FROM host_timeout_events te
		         WHERE te.discovery_run_id = dj.id),
		       (SELECT COUNT(*) FROM host_observations o
		         WHERE o.run_id=dj.id AND o.observation_kind='discovery' AND o.discovery_status_from IS NOT NULL)
		FROM discovery_jobs dj
		WHERE dj.started_at IS NOT NULL
		ORDER BY at DESC
		LIMIT $1`

	recentHostStatusQuery = `
		SELECT se.host_id::text,
		       host(h.ip_address),
		       se.from_status,
		       se.to_status,
		       se.changed_at
		FROM host_status_events se
		JOIN hosts h ON h.id = se.host_id
		ORDER BY se.changed_at DESC
		LIMIT $1`
)

// ListRecentActivity returns up to limit of the most recent scan, discovery
// and host status events, newest first. It returns an empty, non-nil slice
// when there is no activity.
func (r *ActivityRepository) ListRecentActivity(ctx context.Context, limit int) ([]ActivityEvent, error) {
	events := make([]ActivityEvent, 0)

	scans, err := r.query(ctx, recentScansQuery, limit, "list recent scans", scanScanActivity)
	if err != nil {
		return nil, err
	}
	discoveries, err := r.query(ctx, recentDiscoveriesQuery, limit, "list recent discoveries", scanDiscoveryActivity)
	if err != nil {
		return nil, err
	}
	hosts, err := r.query(ctx, recentHostStatusQuery, limit, "list recent host status changes", scanHostActivity)
	if err != nil {
		return nil, err
	}

	events = append(events, scans...)
	events = append(events, discoveries...)
	events = append(events, hosts...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.After(events[j].At) })
	if len(events) > limit {
		events = events[:limit]
	}
	return events, nil
}

// query runs q with limit and converts each row with scan.
func (r *ActivityRepository) query(
	ctx context.Context,
	q string,
	limit int,
	op string,
	scan func(*sql.Rows) (ActivityEvent, error),
) ([]ActivityEvent, error) {
	rows, err := r.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, sanitizeDBError(op, err)
	}
	defer func() { _ = rows.Close() }()

	var out []ActivityEvent
	for rows.Next() {
		ev, scanErr := scan(rows)
		if scanErr != nil {
			return nil, sanitizeDBError(op, scanErr)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError(op, err)
	}
	return out, nil
}

func scanScanActivity(rows *sql.Rows) (ActivityEvent, error) {
	ev := ActivityEvent{Kind: ActivityKindScan}
	err := rows.Scan(&ev.ID, &ev.Status, &ev.At, &ev.Target, &ev.Error)
	return ev, err
}

func scanDiscoveryActivity(rows *sql.Rows) (ActivityEvent, error) {
	ev := ActivityEvent{Kind: ActivityKindDiscovery}
	err := rows.Scan(&ev.ID, &ev.Status, &ev.At, &ev.Target, &ev.HostsFound, &ev.NewHosts,
		&ev.GoneHosts, &ev.ChangedHosts)
	return ev, err
}

func scanHostActivity(rows *sql.Rows) (ActivityEvent, error) {
	ev := ActivityEvent{Kind: ActivityKindHostStatus}
	err := rows.Scan(&ev.ID, &ev.Target, &ev.OldStatus, &ev.NewStatus, &ev.At)
	return ev, err
}
