package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// prepare checks the request against locked inventory. Nothing is written yet.
// A shared MAC, or none, does not block: identification links the address only.
func (h *hostIdentification) prepare(ctx context.Context) error {
	if target := h.change.TargetDeviceID; target != nil {
		if err := checkDevicesNotMerged(ctx, h.tx, []uuid.UUID{*target}); err != nil {
			return err
		}
		if !h.targetFound {
			return apierrors.ErrNotFoundWithID("device", target.String())
		}
		if strings.TrimSpace(h.targetName) == "" {
			return apierrors.ErrConflictWithReason("device", "name the device before linking an address")
		}
	}
	if err := h.lockHost(ctx); err != nil {
		return err
	}
	if target := h.change.TargetDeviceID; target != nil {
		return checkHostKeepSeparate(ctx, h.tx, h.host, *target, hostIdentificationResource)
	}
	return nil
}

// Lock only the host: no MAC claim is read or written, and any MAC change
// advances the revision checked here.
func (h *hostIdentification) lockHost(ctx context.Context) error {
	if err := lockAddressOwners(ctx, h.tx, h.host, ""); err != nil {
		return err
	}
	const query = `SELECT COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=$1),0),
		device_id, retired_at IS NOT NULL, mac_address::text, host(ip_address),
		masklen(ip_address) = CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END
		FROM hosts WHERE id=$1`
	var revision int64
	var device uuid.NullUUID
	var retired, single bool
	err := h.tx.QueryRowContext(ctx, query, h.host).Scan(&revision, &device, &retired, &h.mac, &h.ip, &single)
	if errors.Is(err, sql.ErrNoRows) {
		return apierrors.ErrNotFoundWithID("host", h.host.String())
	}
	if err != nil {
		return sanitizeDBError("lock identified host", err)
	}
	switch {
	case retired:
		return apierrors.ErrConflictWithReason("host", "host is retired")
	case revision != *h.change.IdentityRevision:
		return apierrors.ErrConflictWithReason("host", "host identity changed, review again")
	case !single:
		return apierrors.ErrConflictWithReason("host", "address prefix needs review")
	case device.Valid:
		return apierrors.ErrConflictWithReason(hostIdentificationResource, "address already belongs to a device")
	}
	return nil
}

// apply links the host. The assignment trigger starts the open assignment and
// the revision trigger advances the host revision.
func (h *hostIdentification) apply(ctx context.Context, actor DecisionActor) (uuid.UUID, error) {
	device, name, err := h.destination(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	const link = `UPDATE hosts SET device_id=$1 WHERE id=$2 AND device_id IS NULL AND retired_at IS NULL`
	res, err := h.tx.ExecContext(ctx, link, device, h.host)
	if err != nil {
		return uuid.Nil, sanitizeDBError("link identified host", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return uuid.Nil, apierrors.ErrConflictWithReason(hostIdentificationResource, "host changed, review again")
	}
	// The host is resolved: pending suggestions go, dismissals stay.
	const clearPending = `DELETE FROM device_suggestions WHERE host_id=$1 AND dismissed IS NOT TRUE`
	if _, err := h.tx.ExecContext(ctx, clearPending, h.host); err != nil {
		return uuid.Nil, sanitizeDBError("clear identified host suggestions", err)
	}
	if err := h.record(ctx, actor, device, name); err != nil {
		return uuid.Nil, err
	}
	return device, nil
}

// A new device gets only a name. It is created inside the transaction, so a
// later failure leaves no device behind.
func (h *hostIdentification) destination(ctx context.Context) (uuid.UUID, string, error) {
	if h.change.TargetDeviceID != nil {
		return *h.change.TargetDeviceID, h.targetName, nil
	}
	var id uuid.UUID
	const create = `INSERT INTO devices (name) VALUES ($1) RETURNING id`
	if err := h.tx.QueryRowContext(ctx, create, h.change.NewDeviceName).Scan(&id); err != nil {
		return uuid.Nil, "", sanitizeDBError("create identified device", err)
	}
	return id, h.change.NewDeviceName, nil
}

func (h *hostIdentification) record(ctx context.Context, actor DecisionActor, device uuid.UUID, name string) error {
	const insert = `INSERT INTO host_device_decisions
		(host_id, device_id, device_name, created_device, ip_address, mac_address, identity_revision, reason,
		 actor_kind, api_key_id, oidc_issuer, oidc_subject)
		VALUES ($1, $2, $3, $4, $5::inet, $6::macaddr, $7, $8,
		 $9, NULLIF($10,'')::uuid, NULLIF($11,''), NULLIF($12,''))`
	_, err := h.tx.ExecContext(ctx, insert, h.host, device, name, h.change.createsDevice(), h.ip, h.mac,
		*h.change.IdentityRevision, h.change.Reason, actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject)
	return sanitizeDBError("record host identification", err)
}
