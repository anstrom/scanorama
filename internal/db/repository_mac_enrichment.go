package db

import (
	"context"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

// MACEnrichmentTarget is a server-side inventory snapshot. Keep the original
// with the work request. Rebuilding it from a reply loses the revision guard.
type MACEnrichmentTarget struct {
	hostID    uuid.UUID
	ipAddress string
	networkID uuid.UUID
	cidr      string
	scheduled bool
	revision  int64
	device    uuid.NullUUID
	mac       string
}

// Address returns the inventory address bound to this target.
func (t MACEnrichmentTarget) Address() string { return t.ipAddress }

func (t MACEnrichmentTarget) enrichmentSource() reportSource {
	return reportSource{kind: "enrichment", networkID: &t.networkID, cidr: t.cidr}
}

// MACEnrichmentResult describes the original disposition. A nonzero CandidateID
// identifies a held comparison, even on a replay after that review was closed.
type MACEnrichmentResult struct {
	CandidateID uuid.UUID
	Replay      bool
}

// GetMACEnrichmentTarget checks the registered network and the host's opt-outs.
// Exclusions on overlapping networks apply as they do in ApplicableExclusions.
func (r *HostRepository) GetMACEnrichmentTarget(
	ctx context.Context, networkID, hostID uuid.UUID, scheduled bool,
) (MACEnrichmentTarget, error) {
	if networkID == uuid.Nil || hostID == uuid.Nil {
		return MACEnrichmentTarget{}, apierrors.NewScanError(apierrors.CodeValidation, "missing network or host")
	}
	return enrichmentTarget(ctx, r.db, networkID, hostID, scheduled)
}

func enrichmentTarget(
	ctx context.Context, q sqlx.QueryerContext, networkID, hostID uuid.UUID, scheduled bool,
) (MACEnrichmentTarget, error) {
	// A short prefix can evade an individual exclusion. Even an exact IP
	// is ineligible if another current record shares its address bits.
	// Discovery also uses this check after its tentative insert.
	const query = `SELECT host(h.ip_address), n.cidr::text, COALESCE(r.revision,0), h.device_id,
			COALESCE(h.mac_address::text,'')
		FROM hosts h JOIN networks n ON h.ip_address <<= n.cidr
		LEFT JOIN host_address_revisions r ON r.host_id=h.id
		WHERE n.id=$1 AND h.id=$2 AND n.is_active AND n.scan_enabled
			AND masklen(h.ip_address)=CASE family(h.ip_address) WHEN 4 THEN 32 ELSE 128 END
			AND NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=h.ip_address)
			AND h.retired_at IS NULL AND h.ignore_scanning IS NOT TRUE
			AND NOT ($3 AND h.exclude_scheduled_scans)
			AND NOT EXISTS (
				SELECT 1 FROM network_exclusions e LEFT JOIN networks scope ON scope.id=e.network_id
				WHERE e.enabled AND h.ip_address <<= e.excluded_cidr
					AND (e.network_id IS NULL OR h.ip_address <<= scope.cidr)
			)`
	t := MACEnrichmentTarget{hostID: hostID, networkID: networkID, scheduled: scheduled}
	err := q.QueryRowxContext(ctx, query, networkID, hostID, scheduled).Scan(
		&t.ipAddress, &t.cidr, &t.revision, &t.device, &t.mac)
	if err != nil {
		return MACEnrichmentTarget{}, sanitizeDBError("read enrichment target", err)
	}
	t.ipAddress = enrichmentAddress(t.ipAddress)
	if t.ipAddress == "" {
		return MACEnrichmentTarget{}, apierrors.ErrNotFoundWithID("enrichment target", hostID.String())
	}
	return t, nil
}

// RecordMACEnrichment accepts evidence only for an existing assigned host.
// The caller authenticates the observer and binds the run to its saved target.
// No contact with the host, reachability update or new host is implied.
func (r *HostRepository) RecordMACEnrichment(
	ctx context.Context, target MACEnrichmentTarget, report MACEnrichmentReport,
) (MACEnrichmentResult, error) {
	if err := report.normalize(); err != nil {
		return MACEnrichmentResult{}, err
	}
	if target.networkID == uuid.Nil || target.hostID != report.HostID || target.ipAddress != report.ObservedIP {
		return MACEnrichmentResult{}, apierrors.ErrConflictWithReason("enrichment", "report does not match target")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return MACEnrichmentResult{}, sanitizeDBError("begin MAC enrichment", err)
	}
	defer rollbackTx(tx)

	if err := target.lock(ctx, tx, report.MAC); err != nil {
		return MACEnrichmentResult{}, err
	}
	// A fresh statement sees reports committed by the writer we waited for.
	// An exact retry remains harmless even after a later retirement or edit.
	if prior, err := report.replay(ctx, tx, target.enrichmentSource()); err != nil || prior.Replay {
		return prior, err
	}
	result, err := target.store(ctx, tx, report)
	if err != nil {
		return MACEnrichmentResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return MACEnrichmentResult{}, sanitizeDBError("commit MAC enrichment", err)
	}
	if result.CandidateID == uuid.Nil {
		r.refreshAfterMACDecision(ctx, target.hostID)
	}
	return result, nil
}

func (t MACEnrichmentTarget) store(
	ctx context.Context, tx *sqlx.Tx, report MACEnrichmentReport,
) (MACEnrichmentResult, error) {
	current, err := enrichmentTarget(ctx, tx, t.networkID, t.hostID, t.scheduled)
	if err != nil && !apierrors.IsNotFound(err) {
		return MACEnrichmentResult{}, err
	}
	if current != t {
		return MACEnrichmentResult{}, apierrors.ErrConflictWithReason("enrichment", "target changed")
	}
	var device *uuid.UUID
	if t.device.Valid {
		device = &t.device.UUID
	}
	if t.mac == "" || t.mac == report.MAC {
		return MACEnrichmentResult{}, report.accept(ctx, tx, device, t.enrichmentSource())
	}
	if individualMAC(t.mac) == "" {
		return MACEnrichmentResult{}, apierrors.ErrConflictWithReason("host", "invalid stored MAC")
	}
	id, err := report.save(ctx, tx, t.mac, device, t.enrichmentSource())
	return MACEnrichmentResult{CandidateID: id}, err
}

// Follow the review lock order to serialize device claims and link changes.
func (t MACEnrichmentTarget) lock(ctx context.Context, tx *sqlx.Tx, mac string) error {
	if mac == "" {
		return lockAddressOwners(ctx, tx, t.hostID, mac)
	}
	const owner = "SELECT id FROM devices WHERE id=$1 FOR KEY SHARE"
	if t.device.Valid {
		if _, err := tx.ExecContext(ctx, owner, t.device.UUID); err != nil {
			return sanitizeDBError("lock enrichment device", err)
		}
	}
	const claim = `SELECT ` + lockDeviceMAC + ` FROM (SELECT $1::text AS mac) candidate`
	if _, err := tx.ExecContext(ctx, claim, mac); err != nil {
		return sanitizeDBError("lock enrichment MAC", err)
	}
	return lockAddressOwners(ctx, tx, t.hostID, mac)
}

func (report MACEnrichmentReport) recordOwnedMAC(ctx context.Context, tx *sqlx.Tx, device *uuid.UUID) error {
	const claims = `SELECT EXISTS(
		SELECT 1 FROM device_known_macs WHERE mac_address=$1 AND device_id IS DISTINCT FROM $2::uuid
		UNION ALL
		SELECT 1 FROM hosts WHERE mac_address=$1 AND retired_at IS NULL AND device_id IS NOT NULL
			AND device_id IS DISTINCT FROM $2::uuid)`
	var claimed bool
	if err := tx.QueryRowContext(ctx, claims, report.MAC, device).Scan(&claimed); err != nil {
		return sanitizeDBError("check enrichment MAC ownership", err)
	}
	if claimed {
		return apierrors.ErrConflictWithReason("enrichment", "MAC belongs to another device")
	}
	if device != nil {
		if err := recordDeviceMAC(ctx, tx, *device, report.MAC, report.ObservedAt, report.ObservedAt); err != nil {
			return err
		}
	}
	return nil
}

func (report MACEnrichmentReport) accept(
	ctx context.Context, tx *sqlx.Tx, device *uuid.UUID, source reportSource,
) error {
	if err := report.recordOwnedMAC(ctx, tx, device); err != nil {
		return err
	}
	const update = `UPDATE hosts SET mac_address=$2, vendor=COALESCE(NULLIF(vendor,''),NULLIF($3,''))
		WHERE id=$1 AND retired_at IS NULL AND (mac_address IS NULL OR mac_address=$2)
		AND (mac_address IS NULL OR (NULLIF(vendor,'') IS NULL AND $3<>''))`
	if _, err := tx.ExecContext(ctx, update, report.HostID, report.MAC, oui.VendorFor(report.MAC)); err != nil {
		return sanitizeDBError("apply MAC enrichment", err)
	}
	const observation = `INSERT INTO host_observations
		(host_id, observed_ip, device_id_at_observation, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at, observed_mac, observed_network_id, observed_network)
		VALUES ($1,$2,$3,'enrichment',$4,$5,$6,$7,$8,$9,$10,$11)`
	_, err := tx.ExecContext(ctx, observation, report.HostID, report.ObservedIP, device, report.RunID,
		report.observerKind(), report.ObserverID, report.ObserverName, report.ObservedAt, report.MAC,
		source.networkID, source.cidr)
	return sanitizeDBError("store MAC enrichment", err)
}
