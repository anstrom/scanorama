package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

const namedHostBatch = 100

type namedHostCandidate struct {
	ID                               uuid.UUID
	IP, Custom, MDNS, SNMP, Hostname string
}

func (c namedHostCandidate) name() (value, origin string) {
	for _, source := range []struct{ label, value string }{
		{"custom name", c.Custom}, {"mDNS", c.MDNS}, {"SNMP system name", c.SNMP}, {"hostname", c.Hostname},
	} {
		if name := meaningfulDeviceName(source.value, c.IP); name != "" {
			return name, source.label
		}
	}
	return "", ""
}

const namedHostQuery = `SELECT h.id,host(h.ip_address) AS ip,COALESCE(h.custom_name,'') AS custom,
 COALESCE(h.mdns_name,'') AS mdns,COALESCE(s.sys_name,'') AS snmp,COALESCE(h.hostname,'') AS hostname
 FROM hosts h LEFT JOIN host_snmp_data s ON s.host_id=h.id
 WHERE h.retired_at IS NULL AND h.device_id IS NULL
 AND coalesce(h.custom_name,h.mdns_name,s.sys_name,h.hostname) IS NOT NULL
 AND NOT EXISTS (SELECT FROM device_address_assignments WHERE host_id=h.id)`

// CreateNamedDevices considers never-assigned hosts. Filter placeholders in
// pages and isolate writes so one invalid record cannot block later hosts.
func (r *DeviceRepository) CreateNamedDevices(ctx context.Context) (int, error) {
	var after uuid.UUID
	var firstErr error
	total := 0
	for {
		var page []namedHostCandidate
		const query = namedHostQuery + ` AND h.id>$1 ORDER BY h.id LIMIT $2`
		if err := r.db.SelectContext(ctx, &page, query, after, namedHostBatch); err != nil {
			return total, sanitizeDBError("list named hosts", err)
		}
		for _, c := range page {
			after = c.ID
			if name, _ := c.name(); name == "" {
				continue
			}
			created, err := r.createNamedDevice(ctx, c.ID)
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("identify named host %s: %w", c.ID, err)
			}
			if created {
				total++
			}
		}
		if len(page) < namedHostBatch {
			return total, firstErr
		}
	}
}

// Read names and prior assignments again after locking. A detach or pending
// MAC comparison must not be overridden by the background pass.
func (r *DeviceRepository) createNamedDevice(ctx context.Context, id uuid.UUID) (bool, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return false, sanitizeDBError("begin named device", err)
	}
	defer rollbackTx(tx)
	const lock = `SELECT id FROM hosts WHERE id=$1 AND device_id IS NULL AND retired_at IS NULL
 FOR NO KEY UPDATE SKIP LOCKED`
	h := hostIdentification{tx: tx}
	err = tx.QueryRowContext(ctx, lock, id).Scan(&h.host)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("lock named host", err)
	}
	const query = namedHostQuery + ` AND h.id=$1
 AND NOT EXISTS (SELECT FROM host_address_review WHERE host_id=h.id)
 AND NOT EXISTS (SELECT FROM host_address_candidates c WHERE c.host_id=h.id
   AND NOT EXISTS (SELECT FROM host_address_decisions d WHERE d.host_id=h.id
     AND (d.candidate_id=c.id OR d.evidence_key=c.evidence_key)))`
	var c namedHostCandidate
	err = tx.GetContext(ctx, &c, query, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("read named host", err)
	}
	name, source := c.name()
	if name == "" {
		return false, nil
	}
	var rev int64
	const evidence = `SELECT mac_address::text,COALESCE((SELECT revision FROM host_address_revisions
 WHERE host_id=$1),0) FROM hosts WHERE id=$1`
	if err := tx.QueryRowContext(ctx, evidence, id).Scan(&h.mac, &rev); err != nil {
		return false, sanitizeDBError("read named host revision", err)
	}
	h.ip = c.IP
	h.change = HostIdentification{IdentityRevision: &rev, NewDeviceName: name, Reason: "Created from " + source}
	if _, err := h.apply(ctx, DecisionActor{Kind: "system"}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit named device", err)
	}
	return true, nil
}
