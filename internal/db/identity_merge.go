package db

import (
	"context"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/anstrom/scanorama/internal/identity"
)

// Move the inventory before releasing an adopted address. The temporary
// vacancy of the source must not retire services the target is taking over.
// When the target keeps its address, deleting the source bypasses the normal
// vacancy trigger, so explicitly retire the address it leaves behind.
func mergeHostIdentity(
	ctx context.Context, tx *sqlx.Tx, target, source *mergeRecord, plan mergeAddressPlan,
) error {
	if plan.retireSource {
		const retire = `INSERT INTO identity_observations(host_id, observed_at, address, source, state)
			VALUES ($1, clock_timestamp(), $2, 'inventory', 'retired')`
		if _, err := tx.ExecContext(ctx, retire, target.ID, source.IP); err != nil {
			return sanitizeDBError("retire merged address", err)
		}
	}

	const observations = `UPDATE identity_observations SET host_id = $1 WHERE host_id = $2`
	if _, err := tx.ExecContext(ctx, observations, target.ID, source.ID); err != nil {
		return sanitizeDBError("merge identity observations", err)
	}
	if err := mergeIdentityFindings(ctx, tx, target.ID, source.ID); err != nil {
		return sanitizeDBError("merge identity findings", err)
	}

	// track_address_period must preserve the period for an adopted address.
	if _, err := tx.ExecContext(ctx, `SET LOCAL scanorama.merging_host = 'on'`); err != nil {
		return sanitizeDBError("mark host metadata merge", err)
	}
	return nil
}

func mergeIdentityFindings(ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID) error {
	var source, target IdentityReport
	if err := source.loadFindings(ctx, tx.Tx, sourceID); err != nil {
		return err
	}
	if len(source.Findings) == 0 {
		return nil
	}
	if err := target.loadFindings(ctx, tx.Tx, targetID); err != nil {
		return err
	}
	target.Findings = identity.MergeFindings(targetID.String(), target.Findings, source.Findings)
	return target.saveFindings(ctx, tx.Tx, targetID)
}
