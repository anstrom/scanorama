package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	decisionMerge    = "merge"
	decisionSeparate = "keep_separate"
)

// The caller supplies pair(host_id, device_id). Walk only predecessors of
// this destination. A new reason can still reopen a direct dismissal on the
// current device, but cannot overturn an earlier device's decision.
const inheritedDismissalSQL = `EXISTS (
    WITH RECURSIVE inherited(id) AS (
        SELECT source_device_id FROM device_merges WHERE target_device_id=pair.device_id
        UNION
        SELECT m.source_device_id FROM device_merges m JOIN inherited i ON m.target_device_id=i.id
    )
    SELECT 1 FROM inherited i
    WHERE EXISTS (SELECT 1 FROM device_suggestions ds
        WHERE ds.host_id=pair.host_id AND ds.device_id=i.id AND ds.dismissed)
    OR (SELECT action='keep_separate' FROM device_suggestion_decisions
        WHERE host_id=pair.host_id AND device_id=i.id
        ORDER BY decided_at DESC, suggestion_id DESC LIMIT 1)
)`

// AcceptSuggestion links the address to the proposed device and records the evidence.
func (r *DeviceRepository) AcceptSuggestion(ctx context.Context, id uuid.UUID, actor DecisionActor) error {
	return r.decideSuggestion(ctx, id, actor, decisionMerge)
}

// DismissSuggestion records a choice to keep the identities separate.
func (r *DeviceRepository) DismissSuggestion(ctx context.Context, id uuid.UUID, actor DecisionActor) error {
	return r.decideSuggestion(ctx, id, actor, decisionSeparate)
}

// Serialize all decisions on an address, including competing suggestions.
// Lock the evidence until the snapshot and the decision commit together.
func (r *DeviceRepository) decideSuggestion(
	ctx context.Context, id uuid.UUID, actor DecisionActor, action string,
) error {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin device decision", err)
	}
	defer rollbackTx(tx)

	var hostID, deviceID uuid.UUID
	var current uuid.NullUUID
	err = tx.QueryRowContext(ctx, `
		SELECT h.id, s.device_id, h.device_id
		FROM hosts h JOIN device_suggestions s ON s.host_id=h.id
		WHERE s.id=$1 AND s.dismissed=FALSE AND h.retired_at IS NULL
        AND s.device_id=(SELECT d.id FROM devices d JOIN device_suggestions p ON p.device_id=d.id
            WHERE p.id=$1 FOR KEY SHARE OF d)
		FOR UPDATE OF h, s`, id).Scan(&hostID, &deviceID, &current)
	if stderrors.Is(err, sql.ErrNoRows) {
		return checkDecisionReplay(ctx, tx, id, action)
	}
	if err != nil {
		return sanitizeDBError("lock device suggestion", err)
	}
	if current.Valid {
		if action == decisionSeparate {
			return errors.NewScanError(errors.CodeNotFound, "suggestion not found")
		}
		return errors.ErrConflictWithReason("host", "already attached to a device")
	}
	// A merge may have committed while the device lock was pending. Read
	// inherited decisions in a fresh statement after the lock and replay check.
	if action == decisionMerge {
		var blocked bool
		err = tx.GetContext(ctx, &blocked, `SELECT `+inheritedDismissalSQL+`
            FROM (VALUES ($1::uuid,$2::uuid)) pair(host_id,device_id)`, hostID, deviceID)
		if err != nil {
			return sanitizeDBError("check inherited dismissal", err)
		}
		if blocked {
			return errors.ErrConflictWithReason("host", "kept separate from a merged device")
		}
	}
	if err := saveDecision(ctx, tx, id, actor, action); err != nil {
		return err
	}
	if action == decisionMerge {
		if _, err := tx.ExecContext(ctx, `UPDATE hosts SET device_id=$1 WHERE id=$2`, deviceID, hostID); err != nil {
			return sanitizeDBError("attach suggested device", err)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM device_suggestions WHERE id=$1`, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE device_suggestions SET dismissed=TRUE WHERE id=$1`, id)
	}
	if err != nil {
		return sanitizeDBError("resolve device suggestion", err)
	}
	return sanitizeDBError("commit device decision", tx.Commit())
}

// A concurrent reviewer may have committed while the locking SELECT waited.
// A new statement sees that commit. Never repeat a link after a manual detach,
// and never treat a different version of the evidence as the original request.
func checkDecisionReplay(ctx context.Context, tx *sqlx.Tx, id uuid.UUID, action string) error {
	var previous string
	err := tx.QueryRowContext(ctx, `
		SELECT d.action FROM device_suggestion_decisions d
		WHERE d.suggestion_id=$1 AND NOT EXISTS (
			SELECT 1 FROM device_suggestions s WHERE s.host_id=d.host_id
			AND s.device_id=d.device_id AND s.id<>d.suggestion_id
		)`, id).Scan(&previous)
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.NewScanError(errors.CodeNotFound, "suggestion not found")
	}
	if err != nil {
		return sanitizeDBError("read device decision", err)
	}
	if previous != action {
		return errors.ErrConflictWithReason("suggestion", "already resolved with a different decision")
	}
	return nil
}

func saveDecision(ctx context.Context, tx *sqlx.Tx, id uuid.UUID, actor DecisionActor, action string) error {
	const snapshot = `
		INSERT INTO device_suggestion_decisions
			(suggestion_id, action, host_id, observed_ip, device_id, device_name, confidence_score,
			 confidence_reason, suggested_at, actor_kind, actor_name, api_key_id, oidc_issuer, oidc_subject)
		SELECT s.id, $2, h.id, h.ip_address, d.id, d.name, s.confidence_score, s.confidence_reason,
			s.created_at, $3, NULLIF($4,''), NULLIF($5,'')::uuid, NULLIF($6,''), NULLIF($7,'')
		FROM device_suggestions s JOIN hosts h ON h.id=s.host_id JOIN devices d ON d.id=s.device_id
		WHERE s.id=$1 RETURNING suggestion_id`
	var saved uuid.UUID
	err := tx.QueryRowContext(ctx, snapshot, id, action, actor.Kind, actor.Name, actor.APIKeyID,
		actor.OIDCIssuer, actor.OIDCSubject).Scan(&saved)
	return sanitizeDBError("record device decision", err)
}

// DeviceDecision is a public snapshot. Personal and credential identifiers
// remain private to the audit table.
type DeviceDecision struct {
	SuggestionID     uuid.UUID  `json:"suggestion_id"`
	Action           string     `json:"action" enums:"merge,keep_separate"`
	DecidedAt        time.Time  `json:"decided_at"`
	ObservedIP       string     `json:"observed_ip"`
	DeviceID         uuid.UUID  `json:"device_id"`
	DeviceName       string     `json:"device_name"`
	ConfidenceScore  int        `json:"confidence_score"`
	ConfidenceReason *string    `json:"confidence_reason,omitempty"`
	SuggestedAt      *time.Time `json:"suggested_at,omitempty"`
	ActorKind        string     `json:"actor_kind" enums:"api_key,oidc,config_key,unauthenticated"`
}

// GetDeviceDecisions reads a host's decisions in reverse chronological order.
// The outer host lookup distinguishes a missing host from an empty page.
func (r *DeviceRepository) GetDeviceDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]DeviceDecision, int64, error) {
	const query = `
		SELECT (SELECT count(*) FROM device_suggestion_decisions WHERE host_id=h.id),
			COALESCE((SELECT json_agg(page) FROM (
				SELECT suggestion_id, action, decided_at, host(observed_ip) AS observed_ip, device_id, device_name,
					confidence_score, confidence_reason, suggested_at, actor_kind
				FROM device_suggestion_decisions WHERE host_id=h.id
				ORDER BY decided_at DESC, suggestion_id LIMIT $2 OFFSET $3
			) page), '[]'::json)
		FROM hosts h WHERE h.id=$1`
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, query, hostID, limit, offset).Scan(&total, &raw)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, 0, errors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list device decisions", err)
	}
	decisions := make([]DeviceDecision, 0)
	if err := json.Unmarshal(raw, &decisions); err != nil {
		return nil, 0, fmt.Errorf("decode device decisions: %w", err)
	}
	return decisions, total, nil
}
