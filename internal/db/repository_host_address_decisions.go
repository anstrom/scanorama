package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostAddressDecision refers to the exact pending comparison shown to a reviewer.
type HostAddressDecision struct {
	Action          string `json:"action" enums:"keep_separate,merge" binding:"required"`
	EvidenceVersion string `json:"evidence_version" binding:"required"`
}

// DecideHostAddressCandidate resolves an exact comparison. A merge accepts
// its enrichment reports on the current host without reassigning the address.
func (r *HostRepository) DecideHostAddressCandidate(
	ctx context.Context, hostID, candidateID uuid.UUID, decision HostAddressDecision, actor DecisionActor,
) error {
	merge := decision.Action == decisionMerge
	if (!merge && decision.Action != decisionSeparate) || decision.EvidenceVersion == "" {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid address decision")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin address decision", err)
	}
	defer rollbackTx(tx)

	if err := lockAddressReview(ctx, tx, hostID, candidateID, merge); err != nil {
		return err
	}
	if replay, err := decision.replay(ctx, tx, hostID, candidateID); replay || err != nil {
		return err
	}

	rows, _, err := addressCandidates(ctx, tx, hostID, &candidateID, 0, 1)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0].EvidenceVersion != decision.EvidenceVersion {
		return apierrors.ErrConflictWithReason("address candidate", "comparison changed, review again")
	}
	if err := rows[0].saveDecision(ctx, tx, hostID, decision.Action, actor); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return sanitizeDBError("commit address decision", err)
	}
	if merge {
		r.refreshAfterMACMerge(ctx, hostID)
	}
	return nil
}

func lockAddressReview(ctx context.Context, tx *sqlx.Tx, hostID, candidateID uuid.UUID, merge bool) error {
	// Device deletion locks the device before clearing its host links. Take
	// locks in that order when we may register the reported MAC on a device.
	if merge {
		const owner = `SELECT id FROM devices WHERE id = (
			SELECT incumbent_device_id FROM host_address_candidates WHERE host_id=$1 AND id=$2
		) FOR KEY SHARE`
		if _, err := tx.ExecContext(ctx, owner, hostID, candidateID); err != nil {
			return sanitizeDBError("lock device for MAC review", err)
		}
	}

	// Use the same lock as RecordMACConflict. The next statement sees any
	// reports or reviews committed while this request waited for the lock.
	var locked uuid.UUID
	const lock = `SELECT id FROM hosts WHERE id=$1 FOR NO KEY UPDATE`
	if err := tx.QueryRowContext(ctx, lock, hostID).Scan(&locked); err != nil {
		return sanitizeDBError("lock address owner", err)
	}
	return nil
}

// Replays never replace the original audit, even after a new report or retirement.
func (d HostAddressDecision) replay(
	ctx context.Context, tx *sqlx.Tx, hostID, candidateID uuid.UUID,
) (bool, error) {
	const query = `SELECT action, basis_version FROM host_address_decisions WHERE host_id=$1 AND candidate_id=$2`
	var recorded HostAddressDecision
	err := tx.QueryRowContext(ctx, query, hostID, candidateID).Scan(&recorded.Action, &recorded.EvidenceVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("check address decision", err)
	}
	if recorded != d {
		return false, apierrors.ErrConflictWithReason("address candidate", "already decided differently")
	}
	return true, nil
}

func (c *HostAddressCandidate) saveDecision(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, action string, actor DecisionActor,
) error {
	if action == decisionMerge {
		if err := c.mergeReports(ctx, tx, hostID); err != nil {
			return err
		}
	}
	// Snapshot the latest report the reviewer saw. Neither its observer nor
	// the reviewer comes from the decision payload.
	const insert = `INSERT INTO host_address_decisions
		(host_id, candidate_id, observed_ip, incumbent_device_id, action, evidence_key, basis_version,
		 incumbent_evidence, candidate_evidence, observation_kind, run_id, observer_kind, observer_id,
		 observer_name, observed_at, actor_kind, api_key_id, oidc_issuer, oidc_subject)
		SELECT host_id, id, $3, incumbent_device_id, $15, evidence_key, $4,
			incumbent_evidence, candidate_evidence, $5, $6, $7, $8, $9, $10,
			$11, NULLIF($12,'')::uuid, NULLIF($13,''), NULLIF($14,'')
		FROM host_address_candidates WHERE host_id=$1 AND id=$2 RETURNING candidate_id`
	last := c.LatestReport
	var saved uuid.UUID
	err := tx.QueryRowContext(ctx, insert, hostID, c.ID, c.IPAddress, c.EvidenceVersion,
		last.ObservationKind, last.RunID, last.ObserverKind, last.ObserverID, last.ObserverName, last.ObservedAt,
		actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject, action).Scan(&saved)
	return sanitizeDBError("record address decision", err)
}

// These derived fields use committed inventory. A refresh failure must not
// turn a committed review into an apparent failure or replay the merge.
func (r *HostRepository) refreshAfterMACMerge(ctx context.Context, id uuid.UUID) {
	if err := r.RefreshDeviceType(ctx, id); err != nil {
		slog.Warn("device type refresh after MAC merge failed", "host_id", id, "error", err)
	}
	if err := r.RecalculateKnowledgeScore(ctx, id); err != nil {
		slog.Warn("knowledge score refresh after MAC merge failed", "host_id", id, "error", err)
	}
}
