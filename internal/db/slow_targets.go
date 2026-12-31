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
        WHERE t.slow AND (h.ip_address <<= ANY($1::cidr[]) OR lower(rtrim(h.hostname,'.')) = ANY($2::text[]))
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

// BatchSkip is an up host that a Smart batch skips before its page limit.
type BatchSkip struct {
	HostID uuid.UUID
	// Vacated is set when another host holds the host's address. Otherwise an
	// exclusion f asks for covers the host.
	Vacated bool
}

// BatchSkips returns the up hosts in scope f that a Smart batch skips: those
// whose address another host holds, and those f excludes as slow or from
// scheduled scans. A host matching several rules is returned once. Match the
// same score OR staleness criteria applied to the remaining hosts by the service.
func (r *HostRepository) BatchSkips(
	ctx context.Context, f HostFilters, score int, staleBefore *time.Time,
) ([]BatchSkip, error) {
	ids := make([]uuid.UUID, 0)
	err := r.db.SelectContext(ctx, &ids, `SELECT h.id FROM hosts h
		WHERE h.status='up' AND ($1='' OR h.ip_address <<= NULLIF($1,'')::cidr)
		  AND (h.ip_vacated OR ($2 AND h.exclude_scheduled_scans) OR ($3 AND EXISTS (
		    SELECT FROM latest_host_scan_timing t WHERE t.host_id=h.id AND t.slow)))
		ORDER BY h.id`, f.Network, f.ScheduledScan, f.ExcludeSlow)
	if err != nil {
		return nil, sanitizeDBError("list batch skips", err)
	}
	skips := make([]BatchSkip, 0, len(ids))
	if len(ids) == 0 {
		return skips, nil
	}
	now := InventoryTime(ctx)
	hosts, err := r.db.scanHosts(ctx, r.db.evidenceWindow(now), ids, "")
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		h := hosts[id]
		if h == nil {
			continue
		}
		if (score > 0 || staleBefore != nil) &&
			!h.MatchesScope(&h.host, score, staleBefore, f.FillGaps, now) {
			continue
		}
		if f.OSFamily != "" && (h.Family == nil || !osfamily.Equal(*h.Family, f.OSFamily)) {
			continue
		}
		skips = append(skips, BatchSkip{HostID: id, Vacated: h.host.IPVacated})
	}
	return skips, nil
}
