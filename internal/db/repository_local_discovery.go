package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// RecordLocalDiscovery stores a confirmed server result. A different MAC
// is evidence for review, never an update to the incumbent's reachability,
// vendor, timing statistics or device assignment.
func (r *DiscoveryRepository) RecordLocalDiscovery(
	ctx context.Context, h DiscoveredHost,
) (DiscoveryInventoryResult, error) {
	if err := h.normalizeLocal(); err != nil {
		return DiscoveryInventoryResult{}, err
	}
	report := MACEnrichmentReport{
		RunID: h.RunID, ObservedIP: h.IPAddress, MAC: h.MACAddress,
		ObservedAt: h.ObservedAt,
		ObserverID: uuid.MustParse(serverObserverID), ObserverName: serverObserverName,
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("begin local discovery", err)
	}
	defer rollbackTx(tx)

	run, err := h.lockLocalRun(ctx, tx)
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	digest := h.localDigest()
	if run.registered {
		if prior, err := report.discoveryReplay(ctx, tx, digest[:]); err != nil || prior.Replay {
			return prior, err
		}
		if run.stopped {
			return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("local discovery", "run stopped")
		}
	}
	run.sweep = r.sweep
	result, err := h.storeLocal(ctx, tx, report, run)
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	if result.Replay {
		return result, nil
	}
	if run.registered {
		if err := report.saveDiscoveryReceipt(ctx, tx, digest[:], result); err != nil {
			return DiscoveryInventoryResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("commit local discovery", err)
	}
	return result, nil
}

// Preserve the original receipt bytes for reports without a response.
// A retry cannot promote an unknown source to a confirmed ARP response.
func (h DiscoveredHost) localDigest() [sha256.Size]byte {
	data := fmt.Sprintf("local:v1 %s %s %s %q %q %q %d", h.RunID, h.IPAddress,
		h.ObservedAt.Format(time.RFC3339Nano),
		h.MACAddress, h.Method, h.Vendor, h.ResponseTimeMS)
	if h.DiscoveryResponse != "" {
		data += " " + h.DiscoveryResponse
	}
	return sha256.Sum256([]byte(data))
}

func (h *DiscoveredHost) normalizeLocal() error {
	ip, mac := observationIP(h.IPAddress).Unmap(), individualMAC(h.MACAddress)
	if !h.Confirmed() || !ip.IsValid() || (h.MACAddress != "" && mac == "") {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid local observation")
	}
	if h.DiscoveryResponse != "" && (h.DiscoveryResponse != DiscoveryResponseARP || !ip.Is4()) {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid local discovery response")
	}
	h.IPAddress, h.MACAddress = ip.String(), mac
	h.ObservedAt = h.ObservedAt.UTC().Truncate(time.Microsecond)
	return nil
}

type localDiscoveryRun struct {
	sweep               *localSweep
	source              reportSource
	start               time.Time
	registered, stopped bool
}

// Match the lock order of RecordDiscoveryInventory. A local run can have
// no registered network, or no saved job at all. Never infer the scope from
// other networks containing this IP.
func (h DiscoveredHost) lockLocalRun(ctx context.Context, tx *sqlx.Tx) (localDiscoveryRun, error) {
	run := localDiscoveryRun{
		source: reportSource{kind: "discovery", response: h.DiscoveryResponse}, start: h.ObservedAt,
	}
	const network = "SELECT id FROM networks WHERE id=(SELECT network_id FROM discovery_jobs WHERE id=$1) FOR KEY SHARE"
	if _, err := tx.ExecContext(ctx, network, h.RunID); err != nil {
		return run, sanitizeDBError("lock local discovery network", err)
	}
	const query = `SELECT network_id,network::text,method,COALESCE(started_at,created_at,$3),
		status IS DISTINCT FROM 'running' OR completed_at IS NOT NULL,
		$2::inet <<= network AND method IN ('ping','arp','icmp','tcp')
		FROM discovery_jobs WHERE id=$1 FOR NO KEY UPDATE`
	var matches bool
	var networkID *uuid.UUID
	var cidr, method string
	err := tx.QueryRowContext(ctx, query, h.RunID, h.IPAddress, h.ObservedAt).
		Scan(&networkID, &cidr, &method, &run.start, &run.stopped, &matches)
	if errors.Is(err, sql.ErrNoRows) {
		return run, nil
	}
	if err != nil {
		return run, sanitizeDBError("lock local discovery job", err)
	}
	run.registered = true
	if matches && method == h.Method {
		run.source.networkID, run.source.cidr, run.source.method = networkID, cidr, method
	}
	return run, nil
}

type localOwner struct {
	id          uuid.UUID
	device      *uuid.UUID
	prior       *string
	mac, vendor string
}

// When the host is linked, accepting a MAC also records a device claim.
// Lock device, MAC and matching hosts in the same order as enrichment,
// then verify the original link under lock before using it.
func (h DiscoveredHost) lockLocalOwner(ctx context.Context, tx *sqlx.Tx) (localOwner, error) {
	var owner localOwner
	var target MACEnrichmentTarget
	if h.MACAddress != "" {
		const find = "SELECT id, device_id FROM hosts WHERE ip_address=$1 AND retired_at IS NULL"
		if err := tx.QueryRowContext(ctx, find, h.IPAddress).Scan(&target.hostID, &target.device); err != nil {
			return owner, sanitizeDBError("find local discovery host", err)
		}
		if err := target.lock(ctx, tx, h.MACAddress); err != nil {
			return owner, err
		}
	}
	const lock = `SELECT id, device_id, NULLIF(status,'up'), COALESCE(mac_address::text,''), COALESCE(vendor,'')
		FROM hosts WHERE ip_address=$1 AND retired_at IS NULL FOR NO KEY UPDATE`
	err := tx.QueryRowContext(ctx, lock, h.IPAddress).Scan(
		&owner.id, &owner.device, &owner.prior, &owner.mac, &owner.vendor)
	if err != nil {
		return owner, sanitizeDBError("resolve local discovery owner", err)
	}
	if h.MACAddress != "" && (target.hostID != owner.id || target.device.Valid != (owner.device != nil) ||
		(owner.device != nil && target.device.UUID != *owner.device)) {
		return owner, apierrors.ErrConflictWithReason("host", "discovery owner changed")
	}
	return owner, nil
}

func (h DiscoveredHost) storeLocal(
	ctx context.Context, tx *sqlx.Tx, report MACEnrichmentReport, run localDiscoveryRun,
) (DiscoveryInventoryResult, error) {
	const insert = insertDiscoveredHostSQL + `
		ON CONFLICT (ip_address) WHERE retired_at IS NULL DO NOTHING RETURNING id`
	err := tx.QueryRowContext(ctx, insert, h.args()...).Scan(&report.HostID)
	created := err == nil
	var owner localOwner
	if errors.Is(err, sql.ErrNoRows) {
		owner, err = h.lockLocalOwner(ctx, tx)
		if err != nil {
			return DiscoveryInventoryResult{}, err
		}
		report.HostID = owner.id
	} else if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("insert local discovery host", err)
	}
	recorded, err := h.checkLocalHistory(ctx, tx, report.HostID, run)
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	if recorded {
		return DiscoveryInventoryResult{HostID: report.HostID, Replay: true}, nil
	}
	if owner.mac != "" && report.MAC != "" && owner.mac != report.MAC {
		if individualMAC(owner.mac) == "" {
			return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("host", "invalid stored MAC")
		}
		id, err := report.save(ctx, tx, owner.mac, owner.device, run.source)
		if err != nil {
			return DiscoveryInventoryResult{}, err
		}
		return DiscoveryInventoryResult{HostID: report.HostID, CandidateID: id, Outcome: inventoryHeld}, nil
	}
	result := DiscoveryInventoryResult{HostID: report.HostID, Outcome: inventoryCreated}
	if created {
		return result, run.recordCreation(ctx, tx, h, report)
	}
	if err := h.updateLocal(ctx, tx, report, owner); err != nil {
		return DiscoveryInventoryResult{}, err
	}
	result.Outcome = inventoryUpdated
	return result, report.saveDiscoverySighting(ctx, tx, run.source, owner.device, false, owner.prior)
}

func (h DiscoveredHost) updateLocal(
	ctx context.Context, tx *sqlx.Tx, report MACEnrichmentReport, owner localOwner,
) error {
	if owner.device != nil && report.MAC != "" {
		if err := report.recordOwnedMAC(ctx, tx, owner.device); err != nil {
			return err
		}
	}
	if owner.vendor != "" {
		h.Vendor = ""
	}
	const update = updateDiscoveredFields + `
		WHERE ip_address=$1 AND id=$7 AND retired_at IS NULL RETURNING id`
	args := append(h.args(), report.HostID)
	err := tx.QueryRowContext(ctx, update, args...).Scan(&report.HostID)
	return sanitizeDBError("update local discovery host", err)
}

func (h DiscoveredHost) checkLocalHistory(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, run localDiscoveryRun,
) (bool, error) {
	// Check history in a fresh statement after any wait for a concurrent
	// replacement. Older writers and unsaved runs have no receipt.
	// The containment predicate can use the inet index. Compare host bits
	// too, so a retired prefix never blocks a neighbor in the same subnet.
	const history = `SELECT EXISTS (SELECT 1 FROM hosts
			WHERE ip_address >>= $1::inet AND host(ip_address)::inet=$1 AND retired_at >= $2),
		EXISTS (SELECT 1 FROM host_address_review WHERE address=$1),
		(SELECT bool_and(discovery_response IS NOT DISTINCT FROM NULLIF($5::text,'')) FROM (
			SELECT discovery_response FROM host_observations
			WHERE host_id=$3 AND observation_kind='discovery' AND run_id=$4
			UNION ALL SELECT discovery_response FROM host_address_candidate_observations
			WHERE host_id=$3 AND observation_kind='discovery' AND run_id=$4
		) reports)`
	var replaced, review bool
	var sameResponse sql.NullBool // NULL when neither history contains this run.
	err := tx.QueryRowContext(ctx, history, h.IPAddress, run.start, hostID, h.RunID, h.DiscoveryResponse).
		Scan(&replaced, &review, &sameResponse)
	if err != nil {
		return false, sanitizeDBError("check local discovery history", err)
	}
	if replaced || (sameResponse.Valid && (run.registered || !sameResponse.Bool)) {
		return false, apierrors.ErrConflictWithReason("local discovery", "owner changed or run already recorded")
	}
	if review && !sameResponse.Valid {
		return false, apierrors.ErrConflictWithReason("local discovery", "address prefix needs review")
	}
	return sameResponse.Valid, nil
}
