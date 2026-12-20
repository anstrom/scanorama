package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostAddressDecision refers to the exact pending comparison shown to a reviewer.
type HostAddressDecision struct {
	Action          string `json:"action" enums:"keep_separate" binding:"required"`
	EvidenceVersion string `json:"evidence_version" binding:"required"`
}

// DecideHostAddressCandidate keeps the reported identity separate without
// creating a second occupant. The audit row resolves this comparison. Later
// reports with the same evidence still belong to the original candidate.
func (r *HostRepository) DecideHostAddressCandidate(
	ctx context.Context, hostID, candidateID uuid.UUID, decision HostAddressDecision, actor DecisionActor,
) error {
	if decision.Action != decisionSeparate || decision.EvidenceVersion == "" {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid address decision")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin address decision", err)
	}
	defer rollbackTx(tx)

	// Use the same lock as RecordMACConflict. The next statement sees any
	// reports or reviews committed while this request waited for the lock.
	var locked uuid.UUID
	const lock = `SELECT id FROM hosts WHERE id=$1 FOR NO KEY UPDATE`
	if err = tx.QueryRowContext(ctx, lock, hostID).Scan(&locked); err != nil {
		return sanitizeDBError("lock address owner", err)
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
	if err := rows[0].keepSeparate(ctx, tx, hostID, actor); err != nil {
		return err
	}
	return sanitizeDBError("commit address decision", tx.Commit())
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

func (c HostAddressCandidate) keepSeparate(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, actor DecisionActor,
) error {
	// Snapshot the latest report the reviewer saw. Neither its observer nor
	// the reviewer comes from the decision payload.
	const insert = `INSERT INTO host_address_decisions
		(host_id, candidate_id, observed_ip, incumbent_device_id, action, evidence_key, basis_version,
		 incumbent_evidence, candidate_evidence, observation_kind, run_id, observer_kind, observer_id,
		 observer_name, observed_at, actor_kind, api_key_id, oidc_issuer, oidc_subject)
		SELECT host_id, id, $3, incumbent_device_id, 'keep_separate', evidence_key, $4,
			incumbent_evidence, candidate_evidence, $5, $6, $7, $8, $9, $10,
			$11, NULLIF($12,'')::uuid, NULLIF($13,''), NULLIF($14,'')
		FROM host_address_candidates WHERE host_id=$1 AND id=$2 RETURNING candidate_id`
	last := c.LatestReport
	var saved uuid.UUID
	err := tx.QueryRowContext(ctx, insert, hostID, c.ID, c.IPAddress, c.EvidenceVersion,
		last.ObservationKind, last.RunID, last.ObserverKind, last.ObserverID, last.ObserverName, last.ObservedAt,
		actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject).Scan(&saved)
	return sanitizeDBError("record address decision", err)
}
