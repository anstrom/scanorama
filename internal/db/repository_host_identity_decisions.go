package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostIdentityDecision applies to exactly the evidence and ownership shown in a comparison.
type HostIdentityDecision struct {
	Action          string `json:"action" enums:"merge,keep_separate" binding:"required"`
	EvidenceVersion string `json:"evidence_version" binding:"required"`
	DeviceName      string `json:"device_name,omitempty" maxLength:"255"`
}

// DecideHostIdentity rechecks the review against the same query that produced
// it. Only an unassigned address can acquire a device through this operation.
func (r *HostRepository) DecideHostIdentity(
	ctx context.Context, hostID, otherID uuid.UUID, decision HostIdentityDecision, actor DecisionActor,
) error {
	if hostID == otherID || (decision.Action != decisionMerge && decision.Action != decisionSeparate) {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid identity decision")
	}
	decision.DeviceName = strings.TrimSpace(decision.DeviceName)
	low, high := hostID, otherID
	if bytes.Compare(low[:], high[:]) > 0 {
		low, high = high, low
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin identity decision", err)
	}
	defer rollbackTx(tx)
	if err := lockIdentityPair(ctx, tx, low, high); err != nil {
		return err
	}
	if replay, err := identityReplay(ctx, tx, low, high, decision); replay || err != nil {
		return err
	}

	rows, _, err := compareIdentities(ctx, tx, low, &high, 0, 1)
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].EvidenceVersion != decision.EvidenceVersion {
		return apierrors.ErrConflictWithReason("identity match", "comparison changed, review again")
	}
	if err := rows[0].resolve(ctx, tx, low, decision, actor); err != nil {
		return err
	}
	return sanitizeDBError("commit identity decision", tx.Commit())
}

// Lock devices before hosts, as in ON DELETE SET NULL. Serialize overlapping
// pairs in UUID order, including when reviewers start from opposite addresses.
func lockIdentityPair(ctx context.Context, tx *sqlx.Tx, low, high uuid.UUID) error {
	var ids []uuid.UUID
	const owners = `SELECT id FROM devices WHERE id IN
		(SELECT device_id FROM hosts WHERE id IN ($1,$2)) ORDER BY id FOR SHARE`
	if err := tx.SelectContext(ctx, &ids, owners, low, high); err != nil {
		return sanitizeDBError("lock identity owners", err)
	}
	const hosts = `SELECT id FROM hosts WHERE id IN ($1,$2) ORDER BY id FOR NO KEY UPDATE`
	if err := tx.SelectContext(ctx, &ids, hosts, low, high); err != nil {
		return sanitizeDBError("lock identity addresses", err)
	}
	const pairSize = 2
	if len(ids) != pairSize {
		return apierrors.NewScanError(apierrors.CodeNotFound, "host not found")
	}
	return nil
}

// A retry after manual detachment acknowledges the original decision without
// ever restoring a link. A superseded decision cannot authorize a retry.
func identityReplay(
	ctx context.Context, tx *sqlx.Tx, low, high uuid.UUID, d HostIdentityDecision,
) (bool, error) {
	const query = `SELECT action, CASE WHEN created_device THEN result_device_name ELSE '' END
		FROM host_identity_decisions WHERE host_low=$1 AND host_high=$2 AND superseded_at IS NULL
		AND basis_version=$3`
	var action, name string
	err := tx.QueryRowContext(ctx, query, low, high, d.EvidenceVersion).Scan(&action, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("read identity decision", err)
	}
	if action != d.Action || name != d.DeviceName {
		return false, apierrors.ErrConflictWithReason("identity match", "already decided differently")
	}
	return true, nil
}

func (c identityComparison) resolve(
	ctx context.Context, tx *sqlx.Tx, low uuid.UUID, d HostIdentityDecision, actor DecisionActor,
) error {
	create := d.Action == decisionMerge && c.SelectedDeviceID == nil && c.DeviceID == nil
	const maxDeviceName = 255
	if create != (d.DeviceName != "") || utf8.RuneCountInString(d.DeviceName) > maxDeviceName ||
		strings.ContainsRune(d.DeviceName, 0) {
		return apierrors.NewScanError(apierrors.CodeValidation, "provide a device name only when creating a device")
	}
	var id *uuid.UUID
	var name *string
	if d.Action == decisionMerge {
		var err error
		id, name, err = c.merge(ctx, tx, low, d.DeviceName)
		if err != nil {
			return err
		}
	}
	if c.PriorID != nil {
		_, err := tx.ExecContext(ctx, `UPDATE host_identity_decisions SET superseded_at=clock_timestamp()
			WHERE id=$1`, *c.PriorID)
		if err != nil {
			return sanitizeDBError("supersede identity decision", err)
		}
	}
	const insert = `INSERT INTO host_identity_decisions
		(host_low, host_high, ip_low, ip_high, device_low_before, device_high_before,
		 action, result_device_id, result_device_name, created_device, basis_version, evidence_keys, evidence,
		 actor_kind, api_key_id, oidc_issuer, oidc_subject)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NULLIF($15,'')::uuid,NULLIF($16,''),NULLIF($17,''))`
	_, err := tx.ExecContext(ctx, insert, low, c.HostID, c.SelectedIPAddress, c.IPAddress,
		c.SelectedDeviceID, c.DeviceID, d.Action, id, name, create, c.EvidenceVersion, pq.Array(c.Keys),
		string(c.audit), actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject)
	return sanitizeDBError("record identity decision", err)
}

func (c identityComparison) merge(
	ctx context.Context, tx *sqlx.Tx, low uuid.UUID, newName string,
) (*uuid.UUID, *string, error) {
	id, name := c.SelectedDeviceID, c.SelectedDeviceName
	expected := int64(1)
	switch {
	case id != nil && c.DeviceID != nil:
		return nil, nil, apierrors.ErrConflictWithReason("identity match", "both hosts already have devices")
	case c.DeviceID != nil:
		id, name = c.DeviceID, c.DeviceName
	case id == nil:
		id, name = new(uuid.UUID), &newName
		err := tx.QueryRowContext(ctx, "INSERT INTO devices (name) VALUES ($1) RETURNING id", newName).Scan(id)
		if err != nil {
			return nil, nil, sanitizeDBError("create identity device", err)
		}
		expected++
	}
	result, err := tx.ExecContext(ctx, `UPDATE hosts SET device_id=$1
		WHERE id IN ($2,$3) AND device_id IS NULL AND retired_at IS NULL`, id, low, c.HostID)
	if err != nil {
		return nil, nil, sanitizeDBError("assign identity device", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return nil, nil, sanitizeDBError("count identity links", err)
	}
	if count != expected {
		return nil, nil, apierrors.ErrConflictWithReason("identity match", "device links changed")
	}
	return id, name, nil
}
