package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const decisionReplace = "replace"

// HostAddressDecision refers to the exact pending comparison shown to a reviewer.
type HostAddressDecision struct {
	Action          string `json:"action" enums:"keep_separate,merge,replace" binding:"required"`
	ConfirmedMAC    string `json:"confirmed_mac,omitempty"`
	EvidenceVersion string `json:"evidence_version" binding:"required"`
}

func (d HostAddressDecision) valid() bool {
	if d.EvidenceVersion == "" {
		return false
	}
	if d.Action == decisionReplace {
		return d.ConfirmedMAC != "" && individualMAC(d.ConfirmedMAC) == d.ConfirmedMAC
	}
	return (d.Action == decisionMerge || d.Action == decisionSeparate) && d.ConfirmedMAC == ""
}

// DecideHostAddressCandidate resolves the exact comparison shown to a reviewer.
// Replacement starts a new ownership interval. Merge continues the existing one.
func (r *HostRepository) DecideHostAddressCandidate(
	ctx context.Context, hostID, candidateID uuid.UUID, decision HostAddressDecision, actor DecisionActor,
) error {
	merge := decision.Action == decisionMerge
	if !decision.valid() {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid address decision")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin address decision", err)
	}
	defer rollbackTx(tx)

	if err := lockAddressReview(ctx, tx, hostID, candidateID, decision); err != nil {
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
	c := &rows[0]
	successor, err := c.replacementID(decision)
	if err != nil {
		return err
	}
	if err := c.saveDecision(ctx, tx, hostID, decision.Action, actor, successor); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return sanitizeDBError("commit address decision", err)
	}
	if successor != nil {
		r.refreshAfterMACDecision(ctx, *successor)
	} else if merge {
		r.refreshAfterMACDecision(ctx, hostID)
	}
	return nil
}

func lockAddressReview(
	ctx context.Context, tx *sqlx.Tx, hostID, candidateID uuid.UUID, decision HostAddressDecision,
) error {
	action := decision.Action
	// Device deletion locks the device before clearing its host links. Take
	// locks in that order when we may register the reported MAC on a device.
	if action == decisionMerge {
		const owner = `SELECT id FROM devices WHERE id = (
			SELECT incumbent_device_id FROM host_address_candidates WHERE host_id=$1 AND id=$2
		) FOR KEY SHARE`
		if _, err := tx.ExecContext(ctx, owner, hostID, candidateID); err != nil {
			return sanitizeDBError("lock device for MAC review", err)
		}
	}

	// A claim can originate on another host. Serialize decisions for this
	// MAC before reading eligibility in a fresh statement. Missing candidates
	// still reach the audit replay check, even after their evidence is gone.
	if action == decisionMerge || action == decisionReplace {
		const claim = `SELECT ` + lockDeviceMAC + ` FROM (
			SELECT candidate_evidence->>'mac' AS mac FROM host_address_candidates
			WHERE host_id=$1 AND id=$2
		) candidate`
		if _, err := tx.ExecContext(ctx, claim, hostID, candidateID); err != nil {
			return sanitizeDBError("lock reviewed MAC", err)
		}
	}

	return lockAddressOwners(ctx, tx, hostID, decision.ConfirmedMAC)
}

// Use the same lock as RecordMACConflict. A previously unlinked host with
// the incoming MAC could be attached to a device. Lock all matching rows
// with the incumbent in UUID order before checking ownership.
func lockAddressOwners(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, mac string) error {
	query := "SELECT id FROM hosts WHERE id=$1"
	args := []any{hostID}
	if mac != "" {
		query += " OR (retired_at IS NULL AND mac_address=$2::macaddr)"
		args = append(args, mac)
	}
	var locked []uuid.UUID
	if err := tx.SelectContext(ctx, &locked, query+" ORDER BY id FOR NO KEY UPDATE", args...); err != nil {
		return sanitizeDBError("lock address owner", err)
	}
	if !slices.Contains(locked, hostID) {
		return apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	return nil
}

// Replays never replace the original audit, even after a new report or retirement.
func (d HostAddressDecision) replay(
	ctx context.Context, tx *sqlx.Tx, hostID, candidateID uuid.UUID,
) (bool, error) {
	const query = `SELECT action, basis_version,
		CASE WHEN action='replace' THEN candidate_evidence->>'mac' ELSE '' END
		FROM host_address_decisions WHERE host_id=$1 AND candidate_id=$2`
	var recorded HostAddressDecision
	err := tx.QueryRowContext(ctx, query, hostID, candidateID).Scan(
		&recorded.Action, &recorded.EvidenceVersion, &recorded.ConfirmedMAC)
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
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, action string, actor DecisionActor, successor *uuid.UUID,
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
		 observer_name, observed_at, actor_kind, api_key_id, oidc_issuer, oidc_subject, replacement_host_id)
		SELECT host_id, id, $3, incumbent_device_id, $15, evidence_key, $4,
			incumbent_evidence, candidate_evidence, $5, $6, $7, $8, $9, $10,
			$11, NULLIF($12,'')::uuid, NULLIF($13,''), NULLIF($14,''), $16
		FROM host_address_candidates WHERE host_id=$1 AND id=$2 RETURNING decided_at`
	last := c.LatestReport
	var at time.Time
	err := tx.QueryRowContext(ctx, insert, hostID, c.ID, c.IPAddress, c.EvidenceVersion,
		last.ObservationKind, last.RunID, last.ObserverKind, last.ObserverID, last.ObserverName, last.ObservedAt,
		actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject, action, successor).Scan(&at)
	if err != nil {
		return sanitizeDBError("record address decision", err)
	}
	if successor != nil {
		return c.replaceOwner(ctx, tx, hostID, *successor, at)
	}
	return nil
}

// These derived fields use committed inventory. A refresh failure must not
// turn a committed review into an apparent failure or replay the decision.
func (r *HostRepository) refreshAfterMACDecision(ctx context.Context, id uuid.UUID) {
	if err := r.RefreshDeviceType(ctx, id); err != nil {
		slog.Warn("device type refresh after MAC decision failed", "host_id", id, "error", err)
	}
	if err := r.RecalculateKnowledgeScore(ctx, id); err != nil {
		slog.Warn("knowledge score refresh after MAC decision failed", "host_id", id, "error", err)
	}
}
