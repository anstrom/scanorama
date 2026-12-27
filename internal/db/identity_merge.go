package db

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/anstrom/scanorama/internal/identity"
)

// Move the inventory before releasing an adopted address. The temporary
// vacancy of the source must not retire services the target is taking over.
// When the target keeps its address, deleting the source bypasses the normal
// vacancy trigger, so explicitly retire the address it leaves behind.
func mergeHostIdentity(ctx context.Context, tx *sqlx.Tx, target, source mergeHostRow) error {
	if !source.ipVacated && !target.shouldAdoptIP(source) {
		const retire = `INSERT INTO identity_observations(host_id, observed_at, address, source, state)
			VALUES ($1, clock_timestamp(), $2, 'inventory', 'retired')`
		if _, err := tx.ExecContext(ctx, retire, target.id, source.ip); err != nil {
			return sanitizeDBError("retire merged address", err)
		}
	}

	// A claim's ID depends on its observation, not its host. Keep every
	// published run and change only the cached host in its subjects.
	const claims = `UPDATE identity_runs r SET claims = (
			SELECT jsonb_agg(jsonb_set(item, '{subject,host_id}', to_jsonb($1::uuid)) ORDER BY n)
			FROM jsonb_array_elements(r.claims) WITH ORDINALITY AS a(item,n)
		)
		FROM identity_observations o
		WHERE o.host_id = $2 AND o.id = r.observation_id AND r.claims <> '[]'`
	if _, err := tx.ExecContext(ctx, claims, target.id, source.id); err != nil {
		return sanitizeDBError("merge identity claims", err)
	}
	const observations = `UPDATE identity_observations SET host_id = $1 WHERE host_id = $2`
	if _, err := tx.ExecContext(ctx, observations, target.id, source.id); err != nil {
		return sanitizeDBError("merge identity observations", err)
	}
	const closures = `INSERT INTO identity_port_closures(host_id, address, port, transport, observed_at)
		SELECT $1, address, port, transport, observed_at FROM identity_port_closures WHERE host_id = $2
		ON CONFLICT(host_id, address, port, transport) DO UPDATE
		SET observed_at = GREATEST(identity_port_closures.observed_at, EXCLUDED.observed_at)`
	if _, err := tx.ExecContext(ctx, closures, target.id, source.id); err != nil {
		return sanitizeDBError("merge identity port closures", err)
	}
	if err := mergeIdentityReviews(ctx, tx, target.id, source.id); err != nil {
		return sanitizeDBError("merge identity reviews", err)
	}

	// The OS observation has already moved with its original timestamp and
	// address. Copying the scalar fields is not a fresh observation.
	if _, err := tx.ExecContext(ctx, `SET LOCAL scanorama.merging_host = 'on'`); err != nil {
		return sanitizeDBError("mark host metadata merge", err)
	}
	return nil
}

func mergeIdentityReviews(ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID) error {
	var source, target IdentityReport
	if err := source.loadReviews(ctx, tx.Tx, sourceID); err != nil {
		return err
	}
	if len(source.Decisions) == 0 && len(source.Findings) == 0 {
		return nil
	}
	if err := target.loadReviews(ctx, tx.Tx, targetID); err != nil {
		return err
	}
	// Decisions are replayed in order. Preserve each log's order for ties,
	// with the target's decision winning an exact tie across hosts.
	target.Decisions = append(source.Decisions, target.Decisions...)
	slices.SortStableFunc(target.Decisions, func(a, b identity.Decision) int {
		return a.DecidedAt.Compare(b.DecidedAt)
	})
	target.Findings = identity.MergeFindings(targetID.String(), target.Findings, source.Findings)
	return target.saveReviews(ctx, tx.Tx, targetID)
}
