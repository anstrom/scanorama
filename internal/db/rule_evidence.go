// Package db: what rules about the inventory need next to HostEvidence.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/identity"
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
	Aliases []string // every address the host had
}

// NamedEvidence reads HostEvidence and the names of the hosts from one snapshot,
// so that no name is newer than the evidence next to it. A host that does not
// exist is left out.
func (r *HostRepository) NamedEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*NamedEvidence, error) {
	if len(ids) == 0 {
		return map[uuid.UUID]*NamedEvidence{}, nil
	}
	if read := r.db.inventory(ctx); read != nil {
		return r.namedEvidence(ctx, read.tx, ids, read.at)
	}
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin named evidence read", err)
	}
	defer func() { _ = tx.Rollback() }()
	return r.namedEvidence(ctx, tx, ids, at)
}

func (r *HostRepository) namedEvidence(ctx context.Context, tx rowsQueryer, ids []uuid.UUID, at time.Time) (
	map[uuid.UUID]*NamedEvidence, error,
) {
	evidence, err := readHostEvidence(ctx, tx, ids, r.db.evidenceWindow(at))
	if err != nil {
		return nil, err
	}
	if err := omitRejectedSMB(ctx, tx, evidence); err != nil {
		return nil, err
	}
	hosts, err := queryHostIdentities(ctx, tx, r.db.evidenceWindow(at), "WHERE h.id = ANY($1::uuid[])", pq.Array(ids))
	if err != nil {
		return nil, err
	}
	aliases, err := readHostAliases(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]*NamedEvidence, len(hosts))
	for _, host := range hosts {
		out[host.ID] = &NamedEvidence{HostEvidence: evidence[host.ID], Host: host, Aliases: aliases[host.ID]}
	}
	return out, nil
}

func omitRejectedSMB(ctx context.Context, q rowsQueryer, evidence map[uuid.UUID]*HostEvidence) error {
	var smb []uuid.UUID
	for id, found := range evidence {
		if found.Detection.smb {
			smb = append(smb, id)
		}
	}
	if len(smb) == 0 {
		return nil
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return err
	}
	live, err := liveDecisions(ctx, q, smb)
	if err != nil {
		return err
	}
	for id, decisions := range live {
		evidence[id].hideRejectedSMB(catalog, decisions)
	}
	return nil
}

// Keep the observation available for technical details and the resolver.
func (e *HostEvidence) hideRejectedSMB(catalog *identity.Catalog, decisions []identity.OperatorDecision) {
	if e.Detection.smb && len(decisions) > 0 && catalog.OSReportRejected(e.Detection.Name, decisions) {
		e.Detection = OSDetection{}
		if !catalog.OSFingerprintRejected(e.fingerprint.Name, decisions) {
			e.Detection = e.fingerprint
		}
	}
}

func readHostAliases(ctx context.Context, q rowsQueryer, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT host_id, host(ip_address) AS alias FROM host_ip_history WHERE host_id = ANY($1::uuid[])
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
