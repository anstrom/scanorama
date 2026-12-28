package db

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// RecordPortScan notes on the host that a scan which probed ports ports stored
// its results, the host having answered at at. An earlier scan stored late does not
// replace a later one. A scan of unknown time is not noted: it would hold back the
// ones that have a time.
func (r *HostRepository) RecordPortScan(ctx context.Context, id uuid.UUID, at time.Time, ports int) error {
	if at.IsZero() {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE hosts SET
			last_port_scan_ports = CASE WHEN last_port_scan_at > $2::timestamptz THEN last_port_scan_ports
				ELSE $3::int END,
			last_port_scan_at = GREATEST(last_port_scan_at, $2::timestamptz)
		WHERE id = $1`, id, at, ports)
	if err != nil {
		return sanitizeDBError("record host port scan", err)
	}
	return nil
}
