// Package db — the names other tables hold for a page of hosts.
package db

import (
	"context"

	"github.com/google/uuid"
)

// attachNames loads the names other tables hold for the hosts, one query per
// table, so that lists resolve the same display name as the host detail.
func (r *HostRepository) attachNames(ctx context.Context, hosts []*Host) error {
	if len(hosts) == 0 {
		return nil
	}
	index := indexHosts(hosts)
	for _, attach := range []func(context.Context, hostIndex) error{
		r.attachDNSZoneNames, r.attachSNMPNames, r.attachCertDNSNames, r.attachPTRNames,
	} {
		if err := attach(ctx, index); err != nil {
			return err
		}
	}
	return nil
}

// attachPTRNames loads, in one query, the names in each host's stored PTR
// records and sets them on the hosts, in the order of ListDNSRecords.
func (r *HostRepository) attachPTRNames(ctx context.Context, hosts hostIndex) error {
	rows, err := r.db.QueryContext(ctx, `
		SELECT host_id, value
		FROM host_dns_records
		WHERE host_id = ANY($1::uuid[]) AND record_type = 'PTR' AND value <> ''
		ORDER BY host_id, value`, hosts.ids)
	if err != nil {
		return sanitizeDBError("host ptr names lookup", err)
	}
	defer rows.Close() //nolint:errcheck

	for rows.Next() {
		var hostID uuid.UUID
		var name string
		if err := rows.Scan(&hostID, &name); err != nil {
			return sanitizeDBError("scan host ptr name", err)
		}
		if h, ok := hosts.byID[hostID]; ok {
			h.PTRNames = append(h.PTRNames, name)
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host ptr names", err)
	}
	return nil
}
