// Package db provides typed repository for the smart scan planner's queries.
package db

import (
	"context"
	"fmt"
	"time"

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

// SuggestionCounts counts hosts per knowledge gap. Hosts last seen before
// staleBefore count as stale. A non-empty networkCIDR restricts the counts to
// hosts inside it; a bare IP matches only that host.
func (r *SmartScanRepository) SuggestionCounts(
	ctx context.Context, staleBefore time.Time, networkCIDR string,
) (SmartScanSuggestionCounts, error) {
	var c SmartScanSuggestionCounts
	row := r.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'up' AND (os_family IS NULL OR os_family = ''))           AS no_os_info,
			COUNT(*) FILTER (WHERE os_family IS NOT NULL AND os_family != ''
			                   AND NOT EXISTS (
			                       SELECT 1 FROM port_scans ps
			                       WHERE ps.host_id = h.id AND ps.state = 'open'))                    AS no_ports,
			COUNT(*) FILTER (WHERE EXISTS (
			                       SELECT 1 FROM port_scans ps
			                       WHERE ps.host_id = h.id AND ps.state = 'open')
			                   AND NOT EXISTS (
			                       SELECT 1 FROM port_banners pb
			                       WHERE pb.host_id = h.id
			                         AND pb.service IS NOT NULL
			                         AND pb.service != ''
			                         AND NOT pb.service_guessed))                         AS no_services,
			COUNT(*) FILTER (WHERE last_seen < $1 AND status <> 'gone')                              AS stale,
			COUNT(*) FILTER (WHERE knowledge_score >= 80)                                            AS well_known,
			COUNT(*)                                                                                  AS total
		FROM hosts h
		WHERE NULLIF($2::text, '') IS NULL OR h.ip_address <<= NULLIF($2::text, '')::inet
	`, staleBefore, networkCIDR)
	if err := row.Scan(&c.NoOSInfo, &c.NoPorts, &c.NoServices, &c.Stale, &c.WellKnown, &c.Total); err != nil {
		return SmartScanSuggestionCounts{}, fmt.Errorf("failed to query suggestion counts: %w", err)
	}
	return c, nil
}

// UpHostsByOSFamily returns the number of hosts that are up per OS family,
// largest first. Hosts with no OS family are left out.
func (r *SmartScanRepository) UpHostsByOSFamily(ctx context.Context) ([]OSFamilyCount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT os_family, COUNT(*) AS host_count
		FROM hosts
		WHERE os_family IS NOT NULL AND os_family != '' AND status = 'up'
		GROUP BY os_family
		ORDER BY host_count DESC`)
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

// HostHasOpenPorts reports whether the host has at least one open port.
func (r *SmartScanRepository) HostHasOpenPorts(ctx context.Context, hostID uuid.UUID) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM port_scans
			WHERE host_id = $1 AND state = 'open'
		)`, hostID,
	).Scan(&exists)
	return exists, err
}

// HostHasIdentifiedServices reports whether the host has at least one port
// banner with a service name that was identified, not guessed from the port
// catalog.
func (r *SmartScanRepository) HostHasIdentifiedServices(ctx context.Context, hostID uuid.UUID) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM port_banners
			WHERE host_id = $1 AND service IS NOT NULL AND service != ''
			  AND NOT service_guessed
		)`, hostID,
	).Scan(&exists)
	return exists, err
}
