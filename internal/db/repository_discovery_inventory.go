package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

// DiscoveryInventoryReport represents one confirmed positive result. The caller
// authenticates the observer and supplies the assigned job, network and schedule
// from trusted state. MAC may be absent. Missing results imply no status change.
type DiscoveryInventoryReport struct {
	NetworkID    uuid.UUID
	RunID        uuid.UUID
	Scheduled    bool
	ObserverID   uuid.UUID
	ObserverName string
	ObservedIP   string
	ObservedAt   time.Time
	MAC          string
}

// DiscoveryInventoryResult preserves the outcome at intake, including the
// original candidate ID if a held report was subsequently reviewed.
type DiscoveryInventoryResult struct {
	HostID      uuid.UUID
	CandidateID uuid.UUID
	Outcome     string
	Replay      bool
}

const (
	inventoryCreated = "created"
	inventoryUpdated = "updated"
	inventoryHeld    = "held"
)

func (d DiscoveryInventoryReport) observation() (MACEnrichmentReport, error) {
	// As on manual host creation, use one address family for IPv4, including
	// mapped input. The same address must share opt-outs and retry receipts.
	ip := observationIP(d.ObservedIP).Unmap()
	report := MACEnrichmentReport{
		RunID: d.RunID, ObserverID: d.ObserverID, ObserverName: d.ObserverName,
		ObservedIP: ip.String(), ObservedAt: d.ObservedAt.UTC().Truncate(time.Microsecond),
		MAC: individualMAC(d.MAC),
	}
	const maxYear = 9999
	if d.NetworkID == uuid.Nil || d.RunID == uuid.Nil || !ip.IsValid() || report.ObservedAt.IsZero() ||
		report.ObservedAt.Year() < 1 || report.ObservedAt.Year() > maxYear || (d.MAC != "" && report.MAC == "") {
		return MACEnrichmentReport{}, apierrors.NewScanError(apierrors.CodeValidation, "invalid discovery report")
	}
	if err := report.normalizeObserver(); err != nil {
		return MACEnrichmentReport{}, err
	}
	return report, nil
}

// Only canonical values with no whitespace enter the digest. A rename of
// the same observer does not change the report or its original snapshot.
func (d DiscoveryInventoryReport) digest(report MACEnrichmentReport) []byte {
	sum := sha256.Sum256([]byte(fmt.Sprintf("v1 %s %s %t %s %s %s %s", d.NetworkID, d.RunID,
		d.Scheduled, report.ObserverID, report.ObservedIP, report.ObservedAt.Format(time.RFC3339Nano), report.MAC)))
	return sum[:]
}

// RecordDiscoveryInventory commits one inventory change and its receipt
// together. A delivery retry cannot affect a later occupant of this address.
func (r *HostRepository) RecordDiscoveryInventory(
	ctx context.Context, d DiscoveryInventoryReport,
) (DiscoveryInventoryResult, error) {
	report, err := d.observation()
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("begin discovery inventory", err)
	}
	defer rollbackTx(tx)

	// Network deletion clears the job's network_id. Take a compatible
	// lock first, before locking the job and triggering a network recount.
	// A missing network still permits a receipt lookup after deletion.
	const network = "SELECT id FROM networks WHERE id=$1 FOR KEY SHARE"
	if _, err := tx.ExecContext(ctx, network, d.NetworkID); err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("lock discovery network", err)
	}

	// Serialize deliveries with cancellation and pruning. Read the receipt
	// in a fresh statement so it includes the commit we just waited for.
	var method string
	var eligible bool
	const lock = `SELECT method, COALESCE(status='running' AND completed_at IS NULL
		AND method IN ('ping','arp','icmp','tcp') AND network_id=$2 AND $3::inet <<= network,false)
		FROM discovery_jobs WHERE id=$1 FOR NO KEY UPDATE`
	err = tx.QueryRowContext(ctx, lock, d.RunID, d.NetworkID, report.ObservedIP).Scan(&method, &eligible)
	if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("lock discovery job", err)
	}
	digest := d.digest(report)
	if prior, err := report.discoveryReplay(ctx, tx, digest); err != nil || prior.Replay {
		return prior, err
	}
	if !eligible {
		return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("discovery", "run or address ineligible")
	}
	result, err := d.store(ctx, tx, report, method)
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	if err := report.saveDiscoveryReceipt(ctx, tx, digest, result); err != nil {
		return DiscoveryInventoryResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("commit discovery inventory", err)
	}
	if result.Outcome != inventoryHeld {
		r.refreshAfterMACDecision(ctx, result.HostID)
	}
	return result, nil
}

func (report MACEnrichmentReport) saveDiscoveryReceipt(
	ctx context.Context, tx *sqlx.Tx, digest []byte, result DiscoveryInventoryResult,
) error {
	const receipt = `INSERT INTO discovery_inventory_receipts
		(run_id,observed_ip,host_id,outcome,candidate_id,report_digest)
		VALUES ($1,$2,$3,$4,$5,$6)`
	id := uuid.NullUUID{UUID: result.CandidateID, Valid: result.Outcome == inventoryHeld}
	_, err := tx.ExecContext(ctx, receipt, report.RunID, report.ObservedIP, result.HostID, result.Outcome, id, digest)
	return sanitizeDBError("save discovery receipt", err)
}

func (report MACEnrichmentReport) discoveryReplay(
	ctx context.Context, tx *sqlx.Tx, digest []byte,
) (DiscoveryInventoryResult, error) {
	const query = `SELECT host_id,outcome,candidate_id,report_digest FROM discovery_inventory_receipts
		WHERE run_id=$1 AND observed_ip=$2`
	var result DiscoveryInventoryResult
	var candidate uuid.NullUUID
	var stored []byte
	err := tx.QueryRowContext(ctx, query, report.RunID, report.ObservedIP).Scan(
		&result.HostID, &result.Outcome, &candidate, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return DiscoveryInventoryResult{}, nil
	}
	if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("read discovery receipt", err)
	}
	if !bytes.Equal(digest, stored) {
		return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("discovery", "report changed on retry")
	}
	result.CandidateID = candidate.UUID
	result.Replay = true
	return result, nil
}

// Resolve the IP under the current-address unique index. A concurrent insert
// wins the race safely. Its row is visible in the next statement.
func (d DiscoveryInventoryReport) store(
	ctx context.Context, tx *sqlx.Tx, report MACEnrichmentReport, method string,
) (DiscoveryInventoryResult, error) {
	const insert = insertDiscoveredHostSQL + `
		ON CONFLICT (ip_address) WHERE retired_at IS NULL DO NOTHING RETURNING id`
	host := DiscoveredHost{IPAddress: report.ObservedIP, Status: "up", Method: method, MACAddress: report.MAC}
	if report.MAC != "" {
		host.Vendor = oui.VendorFor(report.MAC)
	}
	err := tx.QueryRowContext(ctx, insert, host.args()...).Scan(&report.HostID)
	created := err == nil
	if errors.Is(err, sql.ErrNoRows) {
		const find = "SELECT id FROM hosts WHERE ip_address=$1 AND retired_at IS NULL"
		err = tx.QueryRowContext(ctx, find, report.ObservedIP).Scan(&report.HostID)
	}
	if err != nil {
		return DiscoveryInventoryResult{}, sanitizeDBError("resolve discovery address", err)
	}
	target, err := enrichmentTarget(ctx, tx, d.NetworkID, report.HostID, d.Scheduled)
	if err != nil {
		return DiscoveryInventoryResult{}, err
	}
	if !created {
		if err := target.lock(ctx, tx, report.MAC); err != nil {
			return DiscoveryInventoryResult{}, err
		}
		current, err := enrichmentTarget(ctx, tx, d.NetworkID, report.HostID, d.Scheduled)
		if err != nil {
			return DiscoveryInventoryResult{}, err
		}
		if current != target {
			return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("discovery", "owner changed")
		}
	}
	if err := d.checkRun(ctx, tx, report, target); err != nil {
		return DiscoveryInventoryResult{}, err
	}
	return report.applyDiscovery(ctx, tx, target, method, created)
}

// Check after resolving the owner. Replacement can have committed while the
// insert or host lock waited. Earlier writers did not create receipts, so
// an existing sighting or held report is never proof of an exact retry.
func (d DiscoveryInventoryReport) checkRun(
	ctx context.Context, tx *sqlx.Tx, report MACEnrichmentReport, target MACEnrichmentTarget,
) error {
	const query = `SELECT EXISTS (
		SELECT 1 FROM discovery_jobs j WHERE j.id=$1 AND j.network_id=$2 AND j.network=$3::cidr
			AND COALESCE(j.started_at,j.created_at) IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM hosts WHERE ip_address >>= $4::inet AND host(ip_address)::inet=$4
				AND retired_at>=COALESCE(j.started_at,j.created_at))
			AND NOT EXISTS (SELECT 1 FROM host_observations
				WHERE host_id=$5 AND observation_kind='discovery' AND run_id=j.id)
			AND NOT EXISTS (SELECT 1 FROM host_address_candidate_observations
				WHERE host_id=$5 AND observation_kind='discovery' AND run_id=j.id)
	)`
	var allowed bool
	err := tx.QueryRowContext(ctx, query, d.RunID, d.NetworkID, target.cidr,
		report.ObservedIP, report.HostID).Scan(&allowed)
	if err != nil {
		return sanitizeDBError("check discovery assignment", err)
	}
	if !allowed || target.ipAddress != report.ObservedIP {
		return apierrors.ErrConflictWithReason("discovery", "run or address no longer eligible")
	}
	return nil
}

func (report MACEnrichmentReport) applyDiscovery(
	ctx context.Context, tx *sqlx.Tx, t MACEnrichmentTarget, method string, created bool,
) (DiscoveryInventoryResult, error) {
	var device *uuid.UUID
	if t.device.Valid {
		device = &t.device.UUID
	}
	source := reportSource{kind: "discovery", networkID: &t.networkID, cidr: t.cidr, method: method}
	result := DiscoveryInventoryResult{HostID: report.HostID, Outcome: inventoryCreated}
	if report.MAC != "" && t.mac != "" && report.MAC != t.mac {
		if individualMAC(t.mac) == "" {
			return DiscoveryInventoryResult{}, apierrors.ErrConflictWithReason("host", "invalid stored MAC")
		}
		id, err := report.save(ctx, tx, t.mac, device, source)
		return DiscoveryInventoryResult{HostID: report.HostID, Outcome: inventoryHeld, CandidateID: id}, err
	}
	var prior *string
	if !created {
		// A shared MAC at another address is evidence for review. Never
		// auto-link an unassigned host, or transfer a confirmed device claim.
		if device != nil && report.MAC != "" {
			if err := report.recordOwnedMAC(ctx, tx, device); err != nil {
				return DiscoveryInventoryResult{}, err
			}
		}
		// The target lock is held through the observation insert.
		const update = `WITH prior AS (
			SELECT id AS owner_id, NULLIF(status,'up') AS status_from FROM hosts WHERE id=$1 AND retired_at IS NULL
		)
		UPDATE hosts SET status='up', discovery_method=$2,
			last_seen=GREATEST(last_seen,clock_timestamp()), discovery_count=COALESCE(discovery_count,0)+1,
			timeout_count=0, mac_address=COALESCE(mac_address,NULLIF($3,'')::macaddr),
			vendor=CASE WHEN COALESCE(vendor,'')='' AND $4<>'' THEN $4 ELSE vendor END
			FROM prior WHERE id=prior.owner_id RETURNING prior.status_from`
		err := tx.QueryRowContext(ctx, update, report.HostID, method, report.MAC,
			oui.VendorFor(report.MAC)).Scan(&prior)
		if err != nil {
			return DiscoveryInventoryResult{}, sanitizeDBError("update discovery inventory", err)
		}
		result.Outcome = inventoryUpdated
	}
	return result, report.saveDiscoverySighting(ctx, tx, source, device, created, prior)
}

func (report MACEnrichmentReport) saveDiscoverySighting(
	ctx context.Context, tx *sqlx.Tx, source reportSource, device *uuid.UUID, created bool, prior *string,
) error {
	// The transaction may have waited for a link change. Record when the
	// sighting was written, so it cannot predate a link made in that wait.
	const sighting = `INSERT INTO host_observations
		(host_id,observed_ip,device_id_at_observation,observation_kind,run_id,
		 observer_kind,observer_id,observer_name,observed_at,observed_mac,created_host,discovery_status_from,
		 observed_network_id,observed_network,discovery_method,discovery_response,recorded_at)
		VALUES ($1,$2,$3,'discovery',$4,$5,$6,$7,$8,NULLIF($9,'')::macaddr,$10,$11,
			$12,NULLIF($13,'')::cidr,NULLIF($14,''),NULLIF($15,''),clock_timestamp())`
	_, err := tx.ExecContext(ctx, sighting, report.HostID, report.ObservedIP, device, report.RunID,
		report.observerKind(), report.ObserverID, report.ObserverName, report.ObservedAt, report.MAC, created, prior,
		source.networkID, source.cidr, source.method, source.response)
	return sanitizeDBError("store discovery observation", err)
}
