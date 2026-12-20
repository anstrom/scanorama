package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	correctionMove  = "move"
	correctionSplit = "split"

	// devices.name is VARCHAR(255). Reasons follow the manual classification limit.
	maxCorrectionDeviceName = 255
	maxCorrectionReason     = 500
)

// DeviceAddressCorrection moves one address to another device, or splits it
// off into a new device. AssignmentID is the open assignment the operator
// reviewed. Set exactly one of TargetDeviceID and NewDeviceName.
type DeviceAddressCorrection struct {
	IdentityRevision *int64
	AssignmentID     uuid.UUID
	TargetDeviceID   *uuid.UUID
	NewDeviceName    string
	Reason           string
}

func (c DeviceAddressCorrection) normalize(sourceID uuid.UUID) (DeviceAddressCorrection, error) {
	c.NewDeviceName = strings.TrimSpace(c.NewDeviceName)
	c.Reason = strings.TrimSpace(c.Reason)
	invalid := func(msg string) (DeviceAddressCorrection, error) {
		return c, apierrors.NewScanError(apierrors.CodeValidation, msg)
	}
	switch {
	case c.IdentityRevision == nil || *c.IdentityRevision < 0:
		return invalid("reviewed identity revision is required")
	case c.AssignmentID == uuid.Nil:
		return invalid("assignment ID is required")
	case c.Reason == "":
		return invalid("reason is required")
	case utf8.RuneCountInString(c.Reason) > maxCorrectionReason:
		return invalid("reason is too long")
	case (c.TargetDeviceID == nil) == (c.NewDeviceName == ""):
		return invalid("choose either a target device or a new device name")
	case c.TargetDeviceID != nil && *c.TargetDeviceID == uuid.Nil:
		return invalid("target device ID is required")
	case c.TargetDeviceID != nil && *c.TargetDeviceID == sourceID:
		return invalid("target device must differ from the current device")
	case utf8.RuneCountInString(c.NewDeviceName) > maxCorrectionDeviceName:
		return invalid("device name is too long")
	}
	return c, nil
}

func (c DeviceAddressCorrection) action() string {
	if c.TargetDeviceID != nil {
		return correctionMove
	}
	return correctionSplit
}

// The basis names the exact assignment shown to the operator. A retry of the
// same review maps to the same row through UNIQUE (source_device_id, basis_version).
func correctionBasis(sourceID, hostID, assignmentID uuid.UUID, revision int64) string {
	sum := sha256.Sum256([]byte("scanorama:device-correction:v2\x00" +
		sourceID.String() + "\x00" + hostID.String() + "\x00" +
		assignmentID.String() + "\x00" + strconv.FormatInt(revision, 10)))
	return hex.EncodeToString(sum[:])
}

// CorrectDeviceAddress moves the host's current assignment from sourceID to an
// existing device, or to a new device that inherits no settings. History,
// observations and manual fields stay where they were recorded. It returns the
// device that now holds the address. An exact retry returns the original
// destination without writing, whoever sends it.
func (r *DeviceRepository) CorrectDeviceAddress(
	ctx context.Context, sourceID, hostID uuid.UUID, change DeviceAddressCorrection, actor DecisionActor,
) (uuid.UUID, error) {
	change, err := change.normalize(sourceID)
	if err != nil {
		return uuid.Nil, err
	}
	if sourceID == uuid.Nil || hostID == uuid.Nil {
		return uuid.Nil, apierrors.NewScanError(apierrors.CodeValidation, "device and host IDs are required")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return uuid.Nil, sanitizeDBError("begin device correction", err)
	}
	defer rollbackTx(tx)

	c := &deviceCorrection{tx: tx, source: sourceID, host: hostID, change: change,
		basis: correctionBasis(sourceID, hostID, change.AssignmentID, *change.IdentityRevision)}
	if err := c.lockDevices(ctx); err != nil {
		return uuid.Nil, err
	}
	if target, done, err := c.replay(ctx); done || err != nil {
		if err != nil {
			return uuid.Nil, err
		}
		return target, nil
	}
	if err := c.prepare(ctx); err != nil {
		return uuid.Nil, err
	}
	target, err := c.apply(ctx, actor)
	if err != nil {
		return uuid.Nil, err
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, sanitizeDBError("commit device correction", err)
	}
	return target, nil
}

// deviceCorrection carries the locked state of one correction transaction.
type deviceCorrection struct {
	tx           *sqlx.Tx
	source, host uuid.UUID
	change       DeviceAddressCorrection
	basis        string

	names  map[uuid.UUID]string // locked devices that exist
	ip     string               // host address, a single-address inet
	mac    sql.NullString       // canonical host MAC
	macOwn uuid.NullUUID        // device_known_macs owner of mac
}

// Device deletion locks the device before clearing host links, and MAC
// reviews take the device, then the MAC claim, then hosts. Keep that order.
// NO KEY UPDATE serializes corrections on the same devices but still lets
// host links take their key-share lock.
func (c *deviceCorrection) lockDevices(ctx context.Context) error {
	ids := []uuid.UUID{c.source}
	if c.change.TargetDeviceID != nil {
		ids = append(ids, *c.change.TargetDeviceID)
	}
	const lock = `SELECT id, name FROM devices WHERE id = ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`
	rows, err := c.tx.QueryContext(ctx, lock, pqUUIDs(ids))
	if err != nil {
		return sanitizeDBError("lock correction devices", err)
	}
	defer func() { _ = rows.Close() }()
	c.names = make(map[uuid.UUID]string, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return sanitizeDBError("read correction device", err)
		}
		c.names[id] = name
	}
	return sanitizeDBError("lock correction devices", rows.Err())
}

func pqUUIDs(ids []uuid.UUID) any {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return pq.Array(out)
}

// A retry of the same review returns the recorded destination, even after the
// devices changed or were deleted. A different request on that review conflicts.
// The source lock orders this read after a concurrent identical correction.
func (c *deviceCorrection) replay(ctx context.Context) (uuid.UUID, bool, error) {
	const query = `SELECT action, target_device_id, target_name, reason
		FROM device_corrections WHERE source_device_id=$1 AND basis_version=$2`
	var action, name, reason string
	var target uuid.UUID
	err := c.tx.QueryRowContext(ctx, query, c.source, c.basis).Scan(&action, &target, &name, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, sanitizeDBError("check device correction", err)
	}
	same := action == c.change.action() && reason == c.change.Reason
	if c.change.TargetDeviceID != nil {
		same = same && target == *c.change.TargetDeviceID
	} else {
		same = same && name == c.change.NewDeviceName
	}
	if !same {
		return uuid.Nil, false, apierrors.ErrConflictWithReason("device assignment", "already corrected differently")
	}
	return target, true, nil
}

// apply performs the checked correction: the host link change ends the
// reviewed assignment and starts the next one through the assignment trigger.
func (c *deviceCorrection) apply(ctx context.Context, actor DecisionActor) (uuid.UUID, error) {
	target, targetName, err := c.destination(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	const link = `UPDATE hosts SET device_id=$1 WHERE id=$2 AND device_id=$3 AND retired_at IS NULL`
	res, err := c.tx.ExecContext(ctx, link, target, c.host, c.source)
	if err != nil {
		return uuid.Nil, sanitizeDBError("move device address", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return uuid.Nil, apierrors.ErrConflictWithReason("device assignment", "assignment changed, review again")
	}
	var started uuid.UUID
	const current = `SELECT id FROM device_address_assignments
		WHERE host_id=$1 AND device_id=$2 AND ended_at IS NULL`
	if err := c.tx.QueryRowContext(ctx, current, c.host, target).Scan(&started); err != nil {
		return uuid.Nil, sanitizeDBError("read corrected assignment", err)
	}
	if err := c.transferMAC(ctx, target); err != nil {
		return uuid.Nil, err
	}
	// An accepted destination no longer needs a pending suggestion. Preserve dismissals.
	const clearSuggestion = `DELETE FROM device_suggestions WHERE host_id=$1 AND device_id=$2 AND dismissed IS NOT TRUE`
	if _, err := c.tx.ExecContext(ctx, clearSuggestion, c.host, target); err != nil {
		return uuid.Nil, sanitizeDBError("clear corrected suggestion", err)
	}
	if err := c.record(ctx, actor, target, targetName, started); err != nil {
		return uuid.Nil, err
	}
	return target, nil
}

// A split creates a device with only a name. Notes, tags and manual
// classifications stay with the source device.
func (c *deviceCorrection) destination(ctx context.Context) (uuid.UUID, string, error) {
	if c.change.TargetDeviceID != nil {
		return *c.change.TargetDeviceID, c.names[*c.change.TargetDeviceID], nil
	}
	var id uuid.UUID
	const create = `INSERT INTO devices (name) VALUES ($1) RETURNING id`
	if err := c.tx.QueryRowContext(ctx, create, c.change.NewDeviceName).Scan(&id); err != nil {
		return uuid.Nil, "", sanitizeDBError("create split device", err)
	}
	return id, c.change.NewDeviceName, nil
}

func (c *deviceCorrection) record(
	ctx context.Context, actor DecisionActor, target uuid.UUID, targetName string, started uuid.UUID,
) error {
	const insert = `INSERT INTO device_corrections
		(action, source_device_id, target_device_id, source_name, target_name, reason, basis_version,
		 actor_kind, api_key_id, oidc_issuer, oidc_subject)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9,'')::uuid, NULLIF($10,''), NULLIF($11,''))
		RETURNING id`
	var id uuid.UUID
	err := c.tx.QueryRowContext(ctx, insert, c.change.action(), c.source, target, c.names[c.source], targetName,
		c.change.Reason, c.basis, actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject).Scan(&id)
	if err != nil {
		return sanitizeDBError("record device correction", err)
	}
	const host = `INSERT INTO device_correction_hosts
		(correction_id, host_id, ip_address, ended_assignment_id, started_assignment_id)
		VALUES ($1, $2, $3::inet, $4, $5)`
	_, err = c.tx.ExecContext(ctx, host, id, c.host, c.ip, c.change.AssignmentID, started)
	return sanitizeDBError("record corrected address", err)
}

// Validate checks the request before the handler calls the service.
func (c DeviceAddressCorrection) Validate(sourceID uuid.UUID) error {
	_, err := c.normalize(sourceID)
	return err
}
