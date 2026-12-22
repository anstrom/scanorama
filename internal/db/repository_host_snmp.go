// Package db — the SNMP names of a page of hosts.
package db

import (
	"context"

	"github.com/google/uuid"
)

// attachSNMPNames loads, in one query, the sysName SNMP reported for each
// host and sets it on the hosts, so the host list ranks it like the host
// detail does without a query per host.
func (r *HostRepository) attachSNMPNames(ctx context.Context, hosts []*Host) error {
	if len(hosts) == 0 {
		return nil
	}
	byID, ids := indexHosts(hosts)

	rows, err := r.db.QueryContext(ctx, `
		SELECT host_id, sys_name, collected_at
		FROM host_snmp_data
		WHERE host_id = ANY($1::uuid[]) AND sys_name IS NOT NULL`, ids)
	if err != nil {
		return sanitizeDBError("host snmp names lookup", err)
	}
	defer rows.Close() //nolint:errcheck

	for rows.Next() {
		var hostID uuid.UUID
		var name HostSNMPName
		if err := rows.Scan(&hostID, &name.SysName, &name.CollectedAt); err != nil {
			return sanitizeDBError("scan host snmp name", err)
		}
		if h, ok := byID[hostID]; ok {
			h.SNMPName = &name
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host snmp names", err)
	}
	return nil
}
