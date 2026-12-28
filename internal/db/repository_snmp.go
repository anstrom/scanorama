// Package db provides typed repository for SNMP data operations.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
)

// SNMPRepository handles SNMP data persistence.
type SNMPRepository struct {
	db *DB
}

// NewSNMPRepository creates a new SNMPRepository.
func NewSNMPRepository(db *DB) *SNMPRepository {
	return &SNMPRepository{db: db}
}

// BeginRead marks the start of a read. Take it before connecting.
func (r *SNMPRepository) BeginRead(ctx context.Context) (EvidenceRead, error) {
	return r.db.beginRead(ctx)
}

// UpsertSNMPData inserts or replaces the SNMP data read from ip for a host. Nil
// Interfaces mean they could not be read: the stored ones are kept if the same device
// gave them in the same period of the address. All of a newer answer is kept.
//
// It returns false, and writes nothing, when the answer may not be the host's (see
// evidenceOwner).
func (r *SNMPRepository) UpsertSNMPData(ctx context.Context, ip string, d *HostSNMPData) (bool, error) {
	if d.HostID == uuid.Nil {
		return false, fmt.Errorf("host ID is required")
	}
	now := time.Now()
	d.CollectedAt = now.UTC()

	result, err := r.db.ExecContext(ctx, withEvidence+`
		INSERT INTO host_snmp_data
			(host_id, sys_name, sys_descr, sys_location, sys_contact,
			 sys_uptime, if_count, interfaces, community, collected_at, sys_object_id, origin)
		SELECT held.id,$6,$7,$8,$9,$10,$11,COALESCE($12::jsonb, '[]'::jsonb),$13,$14,$15,held.origin FROM held
		ON CONFLICT (host_id) DO UPDATE SET
			sys_name     = EXCLUDED.sys_name,
			sys_descr    = EXCLUDED.sys_descr,
			sys_object_id = EXCLUDED.sys_object_id,
			sys_location = EXCLUDED.sys_location,
			sys_contact  = EXCLUDED.sys_contact,
			sys_uptime   = EXCLUDED.sys_uptime,
			if_count     = EXCLUDED.if_count,
			interfaces   = CASE WHEN $12::jsonb IS NULL
				AND (host_snmp_data.origin).address = (EXCLUDED.origin).address
				AND (host_snmp_data.origin).period = (EXCLUDED.origin).period
				AND ((host_snmp_data.origin).mac <> (EXCLUDED.origin).mac) IS NOT TRUE
				THEN host_snmp_data.interfaces ELSE EXCLUDED.interfaces END,
			community    = EXCLUDED.community,
			collected_at = EXCLUDED.collected_at,
			origin       = EXCLUDED.origin
		WHERE `+notOlder("host_snmp_data", "origin"),
		evidenceArgs(d.HostID, ip, d.Read, now, d.SysName, d.SysDescr, d.SysLocation, d.SysContact,
			d.SysUptime, d.IfCount, d.Interfaces, d.Community, d.CollectedAt, d.SysObjectID)...)
	return evidenceWritten(ctx, r.db, result, err, "upsert SNMP data", d.HostID, ip, d.Read)
}

// GetSNMPData returns SNMP data for a host, or nil if none collected.
func (r *SNMPRepository) GetSNMPData(ctx context.Context, hostID uuid.UUID) (*HostSNMPData, error) {
	d := &HostSNMPData{}
	err := r.db.QueryRowContext(ctx, `
		SELECT host_id, sys_name, sys_descr, sys_location, sys_contact,
		       sys_uptime, if_count, interfaces, community, collected_at, sys_object_id
		FROM host_snmp_data
		WHERE host_id = $1`,
		hostID).Scan(
		&d.HostID, &d.SysName, &d.SysDescr, &d.SysLocation, &d.SysContact,
		&d.SysUptime, &d.IfCount, &d.Interfaces, &d.Community, &d.CollectedAt, &d.SysObjectID)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFound("snmp data")
		}
		return nil, sanitizeDBError("get SNMP data", err)
	}
	return d, nil
}

// ListHostsWithSNMP returns host IDs that have SNMP data collected.
func (r *SNMPRepository) ListHostsWithSNMP(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT host_id FROM host_snmp_data ORDER BY collected_at DESC")
	if err != nil {
		return nil, sanitizeDBError("list SNMP hosts", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing snmp rows", "error", err)
		}
	}()

	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan host ID: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
