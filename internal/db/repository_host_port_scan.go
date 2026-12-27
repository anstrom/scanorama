package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
)

// RecordPortScan notes on the host that a scan which probed ports ports stored
// its results, the host having answered at at (now when zero). An earlier scan
// stored late does not replace a later one.
func (r *HostRepository) RecordPortScan(ctx context.Context, id uuid.UUID, at time.Time, ports int) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE hosts SET
			last_port_scan_ports = CASE
				WHEN last_port_scan_at > COALESCE($2::timestamptz, NOW()) THEN last_port_scan_ports
				ELSE $3::int
			END,
			last_port_scan_at = GREATEST(last_port_scan_at, COALESCE($2::timestamptz, NOW()))
		WHERE id = $1`,
		id, sql.NullTime{Time: at, Valid: !at.IsZero()}, ports)
	if err != nil {
		return sanitizeDBError("record host port scan", err)
	}
	return nil
}
