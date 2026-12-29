// Package db: what rules about the inventory need next to HostEvidence.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// ListHostIDsAfter returns up to limit hosts with an ID after the given one, in the
// order of their IDs. The zero ID starts the list. Unlike an offset, it neither
// skips nor repeats a host when others are added or deleted between two pages.
func (r *HostRepository) ListHostIDsAfter(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM hosts WHERE id > $1 ORDER BY id LIMIT $2`, after, limit)
	if err != nil {
		return nil, sanitizeDBError("list host ids", err)
	}
	defer closeRows(rows)
	ids := make([]uuid.UUID, 0, limit)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan host id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host ids", err)
	}
	return ids, nil
}

// NamedEvidence is the evidence of a host with its names and addresses.
type NamedEvidence struct {
	*HostEvidence
	Host    *Host    // as ListHostIdentities returns it
	Aliases []string // every address the host had, and the names of its device
}

// NamedEvidence reads HostEvidence and the names of the hosts from one snapshot,
// so that no name is newer than the evidence next to it. A host that does not
// exist is left out.
func (r *HostRepository) NamedEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*NamedEvidence, error) {
	out := make(map[uuid.UUID]*NamedEvidence, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	window := r.db.evidenceWindow(at)
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin named evidence read", err)
	}
	defer func() { _ = tx.Rollback() }()
	evidence, err := readHostEvidence(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	hosts, err := queryHostIdentities(ctx, tx, "WHERE h.id = ANY($1::uuid[])", pq.Array(ids))
	if err != nil {
		return nil, err
	}
	aliases, err := readHostAliases(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for _, host := range hosts {
		out[host.ID] = &NamedEvidence{HostEvidence: evidence[host.ID], Host: host, Aliases: aliases[host.ID]}
	}
	return out, nil
}

func readHostAliases(ctx context.Context, q rowsQueryer, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT host_id, host(ip_address) AS alias FROM host_ip_history WHERE host_id = ANY($1::uuid[])
		UNION
		SELECT h.id, d.name FROM hosts h JOIN devices d ON d.id = h.device_id WHERE h.id = ANY($1::uuid[])
		UNION
		SELECT h.id, n.name FROM hosts h JOIN device_known_names n ON n.device_id = h.device_id
		WHERE h.id = ANY($1::uuid[])
		ORDER BY 1, 2`, pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("list host aliases", err)
	}
	defer closeRows(rows)
	out := make(map[uuid.UUID][]string, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var alias string
		if err := rows.Scan(&id, &alias); err != nil {
			return nil, fmt.Errorf("scan host alias: %w", err)
		}
		out[id] = append(out[id], alias)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host aliases", err)
	}
	return out, nil
}

// DNSCacheRepository.Replace keeps just the newest answer for an address,
// including failures. Each value has its own resolved_at. host_dns_records
// dates the copy, which may come from a much older lookup. Only a lookup
// after the current holder got the address can be assigned its period.
var reverseNamesSQL = `
	SELECT hosts.id, dns.resolved_value, dns.resolved_at
	FROM hosts
	JOIN address_periods ownership ON ownership.ip_address = hosts.ip_address
	JOIN dns_cache dns ON dns.direction = 'reverse' AND dns.lookup_key = host(ownership.ip_address)
	WHERE hosts.id = ANY($1::uuid[]) AND dns.last_error IS NULL AND dns.resolved_value <> ''
	  AND dns.resolved_at > ownership.changed_at AND ` + (evidenceAt{
	address: "ownership.ip_address", mac: "NULL::macaddr", observed: "dns.resolved_at",
	period: "ownership.period", transport: "''", port: "0",
}).eligible() + `
	ORDER BY hosts.id, dns.resolved_at DESC, dns.resolved_value`

func readReverseNames(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostEvidence,
) error {
	rows, err := q.QueryContext(ctx, reverseNamesSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read reverse names", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var name ObservedName
		if err := rows.Scan(&id, &name.Name, &name.ObservedAt); err != nil {
			return sanitizeDBError("scan reverse name", err)
		}
		if h := out[id]; h != nil {
			h.ReverseNames = append(h.ReverseNames, name)
		}
	}
	return sanitizeDBError("iterate reverse names", rows.Err())
}
