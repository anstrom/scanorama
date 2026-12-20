package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const correctionResource = "device assignment"

// prepare checks the request against locked inventory. Nothing is written yet.
func (c *deviceCorrection) prepare(ctx context.Context) error {
	if err := c.checkDevices(ctx); err != nil {
		return err
	}
	if err := c.lockHost(ctx); err != nil {
		return err
	}
	if err := c.checkAssignment(ctx); err != nil {
		return err
	}
	if c.change.TargetDeviceID != nil {
		if err := c.checkKeepSeparate(ctx, *c.change.TargetDeviceID); err != nil {
			return err
		}
	}
	return c.checkMAC(ctx)
}

// A device retired by a merge can neither give nor receive addresses, even
// while its row remains. Merge writers lock the device rows held here.
func (c *deviceCorrection) checkDevices(ctx context.Context) error {
	ids := []uuid.UUID{c.source}
	if c.change.TargetDeviceID != nil {
		ids = append(ids, *c.change.TargetDeviceID)
	}
	if err := checkDevicesNotMerged(ctx, c.tx, ids); err != nil {
		return err
	}
	for _, id := range ids {
		if _, ok := c.names[id]; !ok {
			return apierrors.ErrNotFoundWithID("device", id.String())
		}
	}
	return nil
}

// checkDevicesNotMerged rejects any device a merge retired. The caller holds
// the device row locks merge writers take, so the answer cannot change.
func checkDevicesNotMerged(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID) error {
	var merged bool
	const query = `SELECT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id = ANY($1::uuid[]))`
	if err := tx.QueryRowContext(ctx, query, pqUUIDs(ids)).Scan(&merged); err != nil {
		return sanitizeDBError("check merged devices", err)
	}
	if merged {
		return apierrors.ErrConflictWithReason("device", "device was merged into another device")
	}
	return nil
}

// The MAC claim lock comes before the host lock. Read the MAC unlocked, take
// its claim, lock the host with every current host sharing the MAC, then
// confirm the MAC did not change in between.
func (c *deviceCorrection) lockHost(ctx context.Context) error {
	var mac sql.NullString
	err := c.tx.QueryRowContext(ctx, `SELECT mac_address::text FROM hosts WHERE id=$1`, c.host).Scan(&mac)
	if errors.Is(err, sql.ErrNoRows) {
		return apierrors.ErrNotFoundWithID("host", c.host.String())
	}
	if err != nil {
		return sanitizeDBError("read corrected host", err)
	}
	if mac.Valid {
		const claim = `SELECT ` + lockDeviceMAC + ` FROM (SELECT $1::macaddr::text AS mac) candidate`
		if _, err := c.tx.ExecContext(ctx, claim, mac.String); err != nil {
			return sanitizeDBError("lock corrected MAC", err)
		}
	}
	if err := lockAddressOwners(ctx, c.tx, c.host, mac.String); err != nil {
		return err
	}
	return c.readLockedHost(ctx, mac)
}

func (c *deviceCorrection) readLockedHost(ctx context.Context, claimed sql.NullString) error {
	var revision int64
	const query = `SELECT COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=$1),0),
 device_id, retired_at IS NOT NULL, mac_address::text, host(ip_address),
		masklen(ip_address) = CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END
		FROM hosts WHERE id=$1`
	var device uuid.NullUUID
	var retired, single bool
	err := c.tx.QueryRowContext(ctx, query, c.host).Scan(&revision, &device, &retired, &c.mac, &c.ip, &single)
	if errors.Is(err, sql.ErrNoRows) {
		return apierrors.ErrNotFoundWithID("host", c.host.String())
	}
	if err != nil {
		return sanitizeDBError("lock corrected host", err)
	}
	switch {
	case retired:
		return apierrors.ErrConflictWithReason("host", "host is retired")
	case revision != *c.change.IdentityRevision || c.mac != claimed:
		return apierrors.ErrConflictWithReason("host", "host identity changed, review again")
	case !single:
		return apierrors.ErrConflictWithReason("host", "address prefix needs review")
	case !device.Valid || device.UUID != c.source:
		return apierrors.ErrConflictWithReason(correctionResource, "address is no longer on this device")
	}
	return nil
}

// The reviewed assignment must still be the open one for this host and
// device. Lock it so it ends exactly once, through this correction.
func (c *deviceCorrection) checkAssignment(ctx context.Context) error {
	const query = `SELECT host_id=$2 AND device_id=$3 AND ended_at IS NULL
		FROM device_address_assignments WHERE id=$1 FOR UPDATE`
	var open bool
	err := c.tx.QueryRowContext(ctx, query, c.change.AssignmentID, c.host, c.source).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) {
		return apierrors.ErrNotFoundWithID(correctionResource, c.change.AssignmentID.String())
	}
	if err != nil {
		return sanitizeDBError("lock corrected assignment", err)
	}
	if !open {
		return apierrors.ErrConflictWithReason(correctionResource, "assignment changed, review again")
	}
	return nil
}

// Respect Keep separate between this address and the target: a dismissed
// suggestion (including ones from before decisions were audited), a latest
// host-to-device decision, or an active pair decision against any current
// address of the target.
func (c *deviceCorrection) checkKeepSeparate(ctx context.Context, target uuid.UUID) error {
	return checkHostKeepSeparate(ctx, c.tx, c.host, target, correctionResource)
}

// checkHostKeepSeparate reports a conflict on resource when hostID is kept
// separate from target or from any device merged into it.
func checkHostKeepSeparate(ctx context.Context, tx *sqlx.Tx, hostID, target uuid.UUID, resource string) error {
	const query = decisionDevicesCTE + `
 SELECT EXISTS (SELECT 1 FROM history_devices d WHERE
   EXISTS (SELECT 1 FROM device_suggestions WHERE host_id=$1 AND device_id=d.id AND dismissed)
   OR (SELECT action='keep_separate' FROM device_suggestion_decisions
       WHERE host_id=$1 AND device_id=d.id ORDER BY decided_at DESC, suggestion_id DESC LIMIT 1))
  OR EXISTS (SELECT 1 FROM host_identity_decisions i
			JOIN hosts o ON o.id = CASE WHEN i.host_low=$1 THEN i.host_high ELSE i.host_low END
			WHERE $1 IN (i.host_low, i.host_high) AND i.action='keep_separate' AND i.superseded_at IS NULL
				AND o.device_id=$2 AND o.retired_at IS NULL)`
	var separate bool
	if err := tx.QueryRowContext(ctx, query, hostID, target).Scan(&separate); err != nil {
		return sanitizeDBError("check keep separate", err)
	}
	if separate {
		return apierrors.ErrConflictWithReason(resource, "address is kept separate from the target device")
	}
	return nil
}

// The host's MAC moves with the address only when nothing else relies on it:
// no unrelated device knows it and no other current address outside the
// target reports it. A MAC no device knows stays unclaimed; one report on a
// corrected address is not evidence of ownership.
func (c *deviceCorrection) checkMAC(ctx context.Context) error {
	if !c.mac.Valid {
		return nil
	}
	const query = `SELECT (SELECT device_id FROM device_known_macs WHERE mac_address=$1::macaddr),
		EXISTS (SELECT 1 FROM hosts WHERE mac_address=$1::macaddr AND retired_at IS NULL AND id<>$2
			AND (device_id IS NULL OR device_id IS DISTINCT FROM $3::uuid))`
	var shared bool
	err := c.tx.QueryRowContext(ctx, query, c.mac.String, c.host, c.change.TargetDeviceID).Scan(&c.macOwn, &shared)
	if err != nil {
		return sanitizeDBError("check corrected MAC", err)
	}
	if shared {
		return apierrors.ErrConflictWithReason(correctionResource, "MAC address is still in use by another address")
	}
	if c.macOwn.Valid && c.macOwn.UUID != c.source &&
		(c.change.TargetDeviceID == nil || c.macOwn.UUID != *c.change.TargetDeviceID) {
		return apierrors.ErrConflictWithReason(correctionResource, "MAC address belongs to another device")
	}
	return nil
}

// Runs under the MAC claim taken in lockHost. Keeps first and last seen.
func (c *deviceCorrection) transferMAC(ctx context.Context, target uuid.UUID) error {
	if !c.macOwn.Valid || c.macOwn.UUID != c.source {
		return nil
	}
	const move = `UPDATE device_known_macs SET device_id=$1 WHERE mac_address=$2::macaddr AND device_id=$3`
	_, err := c.tx.ExecContext(ctx, move, target, c.mac.String, c.source)
	return sanitizeDBError("transfer known MAC", err)
}
