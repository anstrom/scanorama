// Package db — the DNS zone names of a page of hosts.
package db

import (
	"context"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// hostIndex is the hosts to name, built once for all the lookups of attachNames.
type hostIndex struct {
	byID map[uuid.UUID]*Host
	ids  any // the IDs as a uuid[] query argument
}

func indexHosts(hosts []*Host) hostIndex {
	byID := make(map[uuid.UUID]*Host, len(hosts))
	list := make([]string, 0, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
		list = append(list, h.ID.String())
	}
	return hostIndex{byID: byID, ids: pq.Array(list)}
}

// attachDNSZoneNames loads, in one query, the forward names synced DNS zones
// give each host (A, AAAA and CNAME records for the address it holds now)
// and sets them on the hosts, so the host list resolves display names from
// them without a query per host.
func (r *HostRepository) attachDNSZoneNames(ctx context.Context, hosts hostIndex) error {
	rows, err := r.db.QueryContext(ctx, `
		SELECT h.id, r.fqdn, r.record_type, z.zone_name, r.last_seen
		FROM `+dnsZoneRecordTables+`
		WHERE h.id = ANY($1::uuid[])
		  AND r.record_type IN ('A', 'AAAA', 'CNAME')
		ORDER BY h.id, r.fqdn, r.record_type`, hosts.ids)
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
		if h, ok := hosts.byID[hostID]; ok {
			h.DNSZoneNames = append(h.DNSZoneNames, name)
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host dns zone names", err)
	}
	return nil
}
