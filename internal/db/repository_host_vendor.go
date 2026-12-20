package db

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// HostMAC is a host that has a MAC address but no vendor.
type HostMAC struct {
	ID  uuid.UUID
	MAC string
}

// ListHostsMissingVendor returns up to limit hosts with a MAC address and no
// vendor whose id is greater than after, in id order. Paging by id keeps a
// backfill finite when some MACs have no vendor to give.
func (r *HostRepository) ListHostsMissingVendor(ctx context.Context, after uuid.UUID, limit int) ([]HostMAC, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, mac_address::text FROM hosts
		WHERE mac_address IS NOT NULL AND retired_at IS NULL
		  AND (vendor IS NULL OR vendor = '')
		  AND id > $1
		ORDER BY id
		LIMIT $2`, after, limit)
	if err != nil {
		return nil, sanitizeDBError("list hosts missing vendor", err)
	}
	defer closeRows(rows)

	out := make([]HostMAC, 0)
	for rows.Next() {
		var h HostMAC
		if err := rows.Scan(&h.ID, &h.MAC); err != nil {
			return nil, fmt.Errorf("scan host mac: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate hosts missing vendor: %w", err)
	}
	return out, nil
}

// SetVendorIfEmpty applies a lookup only if the host still has the same MAC
// and no vendor. A review may have accepted a new MAC during the lookup.
func (r *HostRepository) SetVendorIfEmpty(ctx context.Context, host HostMAC, vendor string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE hosts SET vendor = $2
		WHERE id = $1 AND retired_at IS NULL AND (vendor IS NULL OR vendor = '')
		  AND mac_address = $3::macaddr`, host.ID, vendor, host.MAC)
	if err != nil {
		return false, sanitizeDBError("set host vendor", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	return n > 0, nil
}
