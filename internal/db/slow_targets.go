package db

import (
	"context"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// SlowTargetIPs restricts the current timing evidence to the requested scope.
// A hostname matches only the inventory's recorded name. Never resolve DNS
// while previewing a scan. Snapshot even IPs covered by current network
// rules, which may change while a job waits in the queue.
func (r *HostRepository) SlowTargetIPs(ctx context.Context, targets []string) ([]string, error) {
	return r.slowTargetIPs(ctx, targets, false)
}

func (r *HostRepository) slowTargetIPs(ctx context.Context, targets []string, preview bool) ([]string, error) {
	cidrs, hasNames := splitTargets(targets)
	names := make([]string, 0)
	if hasNames {
		for _, target := range targets {
			if parseTargetNet(target) == nil {
				names = append(names, strings.ToLower(strings.TrimSuffix(target, ".")))
			}
		}
	}
	ips := make([]string, 0)
	if len(cidrs) == 0 && len(names) == 0 {
		return ips, nil
	}
	err := r.db.SelectContext(ctx, &ips, `
        SELECT host(h.ip_address)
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
	return ips, nil
}

// A previous job may have skipped particular IPs inside a CIDR. Never
// attribute its timeout to one of those deliberately excluded addresses.
func (r *HostRepository) slowTargetsForFilter(ctx context.Context, f *HostFilters) ([]string, error) {
	if f.SlowScanID == nil {
		return r.slowTargetIPs(ctx, f.SlowTargets, true)
	}
	scan, err := NewScanRepository(r.db).GetScan(ctx, *f.SlowScanID)
	if err != nil {
		return nil, err
	}
	ips, err := r.SlowTargetIPs(ctx, scan.Targets)
	if err != nil || scan.RunOptions == nil {
		return ips, err
	}
	skipped := make(map[string]bool, len(scan.RunOptions.ExcludedIPs))
	for _, ip := range scan.RunOptions.ExcludedIPs {
		skipped[ip] = true
	}
	kept := make([]string, 0, len(ips))
	for _, ip := range ips {
		if !skipped[ip] {
			kept = append(kept, ip)
		}
	}
	return kept, nil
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
