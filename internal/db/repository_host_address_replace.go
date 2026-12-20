package db

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (c *HostAddressCandidate) replacementID(decision HostAddressDecision) (*uuid.UUID, error) {
	if decision.Action != decisionReplace {
		return nil, nil
	}
	if !c.ReplaceAvailable || c.CandidateMAC != decision.ConfirmedMAC {
		return nil, apierrors.ErrConflictWithReason("address candidate", "replacement unavailable for this MAC")
	}
	id := uuid.New()
	return &id, nil
}

// The audit timestamp is the exclusive end of the old occupancy and the
// inclusive start of the next one. Copy only the address and scan opt-outs.
// The reviewed reports predate the handover and stay with the original review.
func (c *HostAddressCandidate) replaceOwner(
	ctx context.Context, tx *sqlx.Tx, hostID, successor uuid.UUID, at time.Time,
) error {
	const handover = `WITH former AS (
		UPDATE hosts SET retired_at=$3
		WHERE id=$1 AND retired_at IS NULL AND ip_address=$4::inet AND mac_address=$5
		RETURNING ip_address, ignore_scanning, exclude_scheduled_scans
	)
	INSERT INTO hosts (id, ip_address, mac_address, vendor, first_seen, last_seen, status,
		ignore_scanning, exclude_scheduled_scans)
	SELECT $2, ip_address, $6, NULLIF($7,''), $3, $3, 'unknown',
		ignore_scanning, exclude_scheduled_scans FROM former`
	res, err := tx.ExecContext(ctx, handover, hostID, successor, at, c.IPAddress, c.IncumbentMAC,
		c.CandidateMAC, c.ReplaceVendor)
	if err != nil {
		return sanitizeDBError("replace address owner", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return apierrors.ErrConflictWithReason("address candidate", "host changed during review")
	}
	return nil
}
