// Package db — the DNS zone names of a page of hosts.
package db

import (
	"context"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// attachDNSZoneNames loads, in one query, the forward names synced DNS zones
// give each host (A, AAAA and CNAME records matched to it) and sets them on
// the hosts, so the host list resolves display names from them without a
// query per host.
func (r *HostRepository) attachDNSZoneNames(ctx context.Context, hosts []*Host) error {
	if len(hosts) == 0 {
		return nil
	}
	byID := make(map[uuid.UUID]*Host, len(hosts))
	ids := make([]string, 0, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
		ids = append(ids, h.ID.String())
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT r.host_id, r.fqdn, r.record_type, z.zone_name, r.last_seen
		FROM dns_zone_records r
		JOIN dns_zones z ON z.id = r.zone_id
		WHERE r.host_id = ANY($1::uuid[])
		  AND r.record_type IN ('A', 'AAAA', 'CNAME')
		ORDER BY r.host_id, r.fqdn, r.record_type`, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("host dns zone names lookup", err)
	}
	defer rows.Close() //nolint:errcheck

	for rows.Next() {
		var hostID uuid.UUID
		var name HostDNSZoneName
		if err := rows.Scan(&hostID, &name.FQDN, &name.RecordType, &name.ZoneName, &name.LastSeen); err != nil {
			return sanitizeDBError("scan host dns zone name", err)
		}
		if h, ok := byID[hostID]; ok {
			h.DNSZoneNames = append(h.DNSZoneNames, name)
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host dns zone names", err)
	}
	return nil
}
