package db

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// SlowTargetIPs restricts the current timing evidence to the requested scope.
// A hostname matches only the inventory's recorded name. Never resolve DNS
// while previewing a scan. Snapshot even IPs covered by current network
// rules, which may change while a job waits in the queue.
func (r *HostRepository) SlowTargetIPs(ctx context.Context, targets []string) ([]string, error) {
	matches, err := r.slowTargetMatches(ctx, targets, false)
	if err != nil {
		return nil, err
	}
	ips := make([]string, 0, len(matches))
	for _, match := range matches {
		ips = append(ips, match.IP)
	}
	return ips, nil
}

// Keep the address used by exclusion rules and the host ID used by inventory
// together so neither requires a second lookup after an address changes hands.
type slowTargetMatch struct {
	IP string    `db:"ip"`
	ID uuid.UUID `db:"id"`
}

func (r *HostRepository) slowTargetMatches(
	ctx context.Context, targets []string, preview bool,
) ([]slowTargetMatch, error) {
	cidrs, hasNames := splitTargets(targets)
	names := make([]string, 0)
	if hasNames {
		for _, target := range targets {
			if parseTargetNet(target) == nil {
				names = append(names, strings.ToLower(strings.TrimSuffix(target, ".")))
			}
		}
	}
	matches := make([]slowTargetMatch, 0)
	if len(cidrs) == 0 && len(names) == 0 {
		return matches, nil
	}
	err := r.db.SelectContext(ctx, &matches, `
        SELECT host(h.ip_address) AS ip, h.id
        FROM hosts h JOIN latest_host_scan_timing t ON h.id = t.host_id
        WHERE h.retired_at IS NULL AND t.slow
          AND (h.ip_address <<= ANY($1::cidr[]) OR lower(rtrim(h.hostname,'.')) = ANY($2::text[]))
          AND (NOT $4 OR NOT EXISTS (
            SELECT FROM network_exclusions e LEFT JOIN networks n ON n.id = e.network_id
            WHERE e.enabled AND h.ip_address <<= e.excluded_cidr
              AND ($3 OR e.network_id IS NULL OR n.cidr && ANY($1::cidr[]))))
        ORDER BY t.ms_per_port DESC, h.id`, pq.Array(cidrs), pq.Array(names), hasNames, preview)
	if err != nil {
		return nil, sanitizeDBError("look up slow targets", err)
	}
	return matches, nil
}

func (r *HostRepository) slowTargetsForFilter(ctx context.Context, f *HostFilters) ([]uuid.UUID, error) {
	targets := f.SlowTargets
	var skipped map[string]bool
	if f.SlowScanID != nil {
		scan, err := NewScanRepository(r.db).GetScan(ctx, *f.SlowScanID)
		if err != nil {
			return nil, err
		}
		targets = scan.Targets
		// Use the stored job's exclusions even if network rules have changed.
		if scan.RunOptions != nil {
			skipped = make(map[string]bool, len(scan.RunOptions.ExcludedIPs))
			for _, ip := range scan.RunOptions.ExcludedIPs {
				skipped[ip] = true
			}
		}
	}

	matches, err := r.slowTargetMatches(ctx, targets, f.SlowScanID == nil)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(matches))
	for _, match := range matches {
		if !skipped[match.IP] {
			ids = append(ids, match.ID)
		}
	}
	return ids, nil
}

// CountBatchExclusions counts up hosts removed before the Smart batch page
// limit. A host matching both rules counts once. Match the same score OR
// staleness criteria applied to the remaining hosts by the service.
func (r *HostRepository) CountBatchExclusions(
	ctx context.Context, f HostFilters, score int, staleBefore *time.Time,
) (int, error) {
	const query = `
		SELECT COUNT(*) FROM hosts h
		WHERE h.retired_at IS NULL AND h.status = 'up'
		  AND ($1 = '' OR h.ip_address <<= NULLIF($1, '')::cidr)
		  AND ($2 = '' OR h.os_family = $2)
		  AND (($3 = 0 AND $4::timestamptz IS NULL) OR h.knowledge_score < $3 OR h.last_seen < $4)
		  AND (($5 AND h.exclude_scheduled_scans) OR ($6 AND EXISTS (
		    SELECT FROM latest_host_scan_timing t WHERE t.host_id = h.id AND t.slow)))`
	var count int
	err := r.db.QueryRowContext(ctx, query, f.Network, osfamily.Canonical(f.OSFamily),
		score, staleBefore, f.ScheduledScan, f.ExcludeSlow).Scan(&count)
	if err != nil {
		return 0, sanitizeDBError("count batch exclusions", err)
	}
	return count, nil
}
