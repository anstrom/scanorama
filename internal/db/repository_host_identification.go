package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const hostIdentificationResource = "host identification"

// HostIdentification links an unassigned current host to an existing device,
// or to a new device created for it. IdentityRevision is the host revision
// the operator reviewed. Set exactly one of TargetDeviceID and NewDeviceName.
type HostIdentification struct {
	IdentityRevision *int64
	TargetDeviceID   *uuid.UUID
	NewDeviceName    string
	Reason           string
}

func (h HostIdentification) normalize() (HostIdentification, error) {
	h.NewDeviceName = strings.TrimSpace(h.NewDeviceName)
	h.Reason = strings.TrimSpace(h.Reason)
	invalid := func(msg string) (HostIdentification, error) {
		return h, apierrors.NewScanError(apierrors.CodeValidation, msg)
	}
	switch {
	case h.IdentityRevision == nil || *h.IdentityRevision < 0:
		return invalid("reviewed identity revision is required")
	case h.Reason == "":
		return invalid("reason is required")
	case utf8.RuneCountInString(h.Reason) > maxCorrectionReason:
		return invalid("reason is too long")
	case (h.TargetDeviceID == nil) == (h.NewDeviceName == ""):
		return invalid("choose either a target device or a new device name")
	case h.TargetDeviceID != nil && *h.TargetDeviceID == uuid.Nil:
		return invalid("target device ID is required")
	case utf8.RuneCountInString(h.NewDeviceName) > maxCorrectionDeviceName:
		return invalid("device name is too long")
	}
	return h, nil
}

// Validate checks the request before the handler calls the service.
func (h HostIdentification) Validate() error {
	_, err := h.normalize()
	return err
}

func (h HostIdentification) createsDevice() bool { return h.TargetDeviceID == nil }

// IdentifyHost links an unassigned current host to an existing device, or to a
// device created for it with only a name. Only the address link changes: MAC
// claims, observations and manual settings stay where they were recorded. It
// returns the device that now holds the address. An exact retry of the same
// review returns the original device without writing, whoever sends it.
func (r *DeviceRepository) IdentifyHost(
	ctx context.Context, hostID uuid.UUID, change HostIdentification, actor DecisionActor,
) (uuid.UUID, error) {
	change, err := change.normalize()
	if err != nil {
		return uuid.Nil, err
	}
	if hostID == uuid.Nil {
		return uuid.Nil, apierrors.NewScanError(apierrors.CodeValidation, "host ID is required")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return uuid.Nil, sanitizeDBError("begin host identification", err)
	}
	defer rollbackTx(tx)

	h := &hostIdentification{tx: tx, host: hostID, change: change}
	if err := h.lock(ctx); err != nil {
		return uuid.Nil, err
	}
	if device, done, err := h.replay(ctx); done || err != nil {
		if err != nil {
			return uuid.Nil, err
		}
		return device, nil
	}
	if err := h.prepare(ctx); err != nil {
		return uuid.Nil, err
	}
	device, err := h.apply(ctx, actor)
	if err != nil {
		return uuid.Nil, err
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, sanitizeDBError("commit host identification", err)
	}
	return device, nil
}

// hostIdentification carries the locked state of one identification transaction.
type hostIdentification struct {
	tx     *sqlx.Tx
	host   uuid.UUID
	change HostIdentification

	targetFound bool           // the existing device was locked
	targetName  string         // its name, snapshot for the audit
	ip          string         // host address, a single-address inet
	mac         sql.NullString // host MAC at review, audit only
}

// Identifications of one host take a transaction advisory lock first, so a
// concurrent identical request, even one creating a device, waits and then
// replays. Then lock the existing device before the host, as corrections do.
// NO KEY UPDATE lets the host link take its key-share lock on the device.
func (h *hostIdentification) lock(ctx context.Context) error {
	const serialize = `SELECT pg_advisory_xact_lock(hashtext('scanorama:host-identification'), hashtext($1::text))`
	if _, err := h.tx.ExecContext(ctx, serialize, h.host.String()); err != nil {
		return sanitizeDBError("lock host identification", err)
	}
	if h.change.TargetDeviceID == nil {
		return nil
	}
	const lock = `SELECT name FROM devices WHERE id=$1 FOR NO KEY UPDATE`
	err := h.tx.QueryRowContext(ctx, lock, *h.change.TargetDeviceID).Scan(&h.targetName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // a replay may still match; prepare reports the missing device
	}
	if err != nil {
		return sanitizeDBError("lock identified device", err)
	}
	h.targetFound = true
	return nil
}

// A retry of the same review returns the recorded device, even after the host
// was detached or deleted or the device deleted. Any other request on that
// review conflicts. The actor is not compared.
func (h *hostIdentification) replay(ctx context.Context) (uuid.UUID, bool, error) {
	const query = `SELECT device_id, device_name, created_device, reason
		FROM host_device_decisions WHERE host_id=$1 AND identity_revision=$2`
	var device uuid.UUID
	var name, reason string
	var created bool
	err := h.tx.QueryRowContext(ctx, query, h.host, *h.change.IdentityRevision).Scan(&device, &name, &created, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, sanitizeDBError("check host identification", err)
	}
	same := created == h.change.createsDevice() && reason == h.change.Reason
	if created {
		same = same && name == h.change.NewDeviceName
	} else {
		same = same && device == *h.change.TargetDeviceID
	}
	if !same {
		return uuid.Nil, false, apierrors.ErrConflictWithReason(hostIdentificationResource,
			"host already identified differently")
	}
	return device, true, nil
}
