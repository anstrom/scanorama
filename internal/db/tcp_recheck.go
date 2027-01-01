package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// OpenTCPPortsForRecheck returns listeners on the address still held by the
// scan's host. The boolean says that it is still safe to probe this address,
// even if there are no open ports. The ownership check uses the scan snapshot.
func (r *PortScanRepository) OpenTCPPortsForRecheck(
	ctx context.Context, host uuid.UUID, key StageKey, read EvidenceRead, scheduled bool,
) (ports []int64, held bool, err error) {
	const query = withEvidence + `
		SELECT ARRAY(SELECT p.port FROM current_ports p
			WHERE p.host_id = held.id AND p.ip_address = $2 AND p.period = $6
			  AND p.transport = 'tcp' AND p.state = 'open' ORDER BY p.port)
		FROM held JOIN hosts h ON h.id = held.id
		WHERE (held.origin).period = $6 AND NOT COALESCE(h.ignore_scanning, false)
		  AND NOT ($7 AND COALESCE(h.exclude_scheduled_scans, false))
		  AND (h.is_vip OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id))`
	var open pq.Int64Array
	// This lookup uses the same ownership inputs as an evidence write,
	// without the vendor used when recording a MAC sighting.
	const ownerArgs = 5
	args := evidenceArgs(host, key.Address, read, time.Now(), "")
	err = r.db.GetContext(ctx, &open, query, append(args[:ownerArgs], key.Period, scheduled)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return open, err == nil, sanitizeDBError("find open TCP ports for recheck", err)
}
