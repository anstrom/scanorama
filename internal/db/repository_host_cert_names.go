// Package db — the DNS-verified certificate names of a page of hosts.
package db

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// attachCertDNSNames loads, in one query, the certificate names that DNS
// resolves to each host (Certificate.DNSNames) and sets them on the hosts,
// so the host list ranks them like the host detail does without a query per
// host. A name served on several ports is listed once.
func (r *HostRepository) attachCertDNSNames(ctx context.Context, hosts []*Host) error {
	if len(hosts) == 0 {
		return nil
	}
	byID, ids := indexHosts(hosts)

	rows, err := r.db.QueryContext(ctx, `
		SELECT c.host_id, n.name
		FROM certificates c
		CROSS JOIN LATERAL unnest(c.dns_names) WITH ORDINALITY AS n(name, ord)
		WHERE c.host_id = ANY($1::uuid[])
		ORDER BY c.host_id, c.port, n.ord`, ids)
	if err != nil {
		return sanitizeDBError("host certificate dns names lookup", err)
	}
	defer rows.Close() //nolint:errcheck

	seen := make(map[uuid.UUID]map[string]bool, len(hosts))
	for rows.Next() {
		var hostID uuid.UUID
		var name string
		if err := rows.Scan(&hostID, &name); err != nil {
			return sanitizeDBError("scan host certificate dns name", err)
		}
		h, ok := byID[hostID]
		if !ok {
			continue
		}
		key := strings.ToLower(name)
		if seen[hostID] == nil {
			seen[hostID] = make(map[string]bool)
		}
		if seen[hostID][key] {
			continue
		}
		seen[hostID][key] = true
		h.CertDNSNames = append(h.CertDNSNames, name)
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host certificate dns names", err)
	}
	return nil
}
