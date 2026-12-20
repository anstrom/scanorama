package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// MACConflictReport is an enrichment observation for an existing inventory
// record. The caller supplies the assigned host and trusted observer identity.
// It must never take these IDs from an untrusted report body.
type MACConflictReport struct {
	HostID       uuid.UUID
	ObservedIP   string
	MAC          string
	RunID        uuid.UUID
	ObserverID   uuid.UUID
	ObserverName string
	ObservedAt   time.Time
}

// Only individual Ethernet addresses can identify an interface. Locally
// administered addresses are valid, but a change never proves replacement.
func individualMAC(raw string) string {
	const ethernetBytes = 6
	mac, err := net.ParseMAC(strings.TrimSpace(raw))
	if err != nil || len(mac) != ethernetBytes || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	return mac.String()
}

func (report *MACConflictReport) normalize() error {
	ip, err := netip.ParseAddr(report.ObservedIP)
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid enrichment address")
	}
	report.ObservedIP = ip.String()
	report.MAC = individualMAC(report.MAC)
	if report.MAC == "" {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid enrichment MAC")
	}
	report.ObservedAt = report.ObservedAt.UTC().Truncate(time.Microsecond)
	const maxYear = 9999
	if report.HostID == uuid.Nil || report.RunID == uuid.Nil || report.ObservedAt.IsZero() ||
		report.ObservedAt.Year() < 1 || report.ObservedAt.Year() > maxYear {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid enrichment host, run or observation time")
	}
	return report.normalizeObserver()
}

func (report *MACConflictReport) normalizeObserver() error {
	report.ObserverName = strings.TrimSpace(report.ObserverName)
	if report.ObserverID.String() == serverObserverID {
		report.ObserverName = serverObserverName
	}
	if report.ObserverID == uuid.Nil || report.ObserverName == "" ||
		!utf8.ValidString(report.ObserverName) || strings.ContainsRune(report.ObserverName, 0) {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid enrichment observer")
	}
	return nil
}

// RecordMACConflict holds conflicting evidence for review without changing
// the host or crediting it with a sighting. It is for enrichment only. Any
// writer accepting enrichment must take this same host lock before checking
// both histories. Discovery and scan run IDs occupy separate namespaces.
func (r *HostRepository) RecordMACConflict(ctx context.Context, report MACConflictReport) (uuid.UUID, error) {
	if err := report.normalize(); err != nil {
		return uuid.Nil, err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return uuid.Nil, sanitizeDBError("begin MAC conflict", err)
	}
	defer rollbackTx(tx)

	var matches, retired bool
	var incumbent string
	var device *uuid.UUID
	const lock = `SELECT ip_address = $2::inet, retired_at IS NOT NULL, COALESCE(mac_address::text, ''), device_id
		FROM hosts WHERE id = $1 FOR NO KEY UPDATE`
	err = tx.QueryRowContext(ctx, lock, report.HostID, report.ObservedIP).Scan(&matches, &retired, &incumbent, &device)
	if err != nil {
		return uuid.Nil, sanitizeDBError("lock enrichment host", err)
	}
	if !matches {
		return uuid.Nil, apierrors.ErrConflictWithReason("host", "enrichment address does not match")
	}

	// Use a fresh statement after the lock, so a concurrent winner's report
	// is visible. An exact retry survives retirement or a later manual edit.
	if id, err := report.replay(ctx, tx); err != nil || id != uuid.Nil {
		return id, err
	}
	if retired {
		return uuid.Nil, apierrors.ErrNotFoundWithID("host", report.HostID.String())
	}
	if individualMAC(incumbent) == "" || incumbent == report.MAC {
		return uuid.Nil, apierrors.ErrConflictWithReason("host", "no conflicting MAC at this address")
	}
	id, err := report.save(ctx, tx, incumbent, device)
	if err != nil {
		return uuid.Nil, err
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, sanitizeDBError("commit MAC conflict", err)
	}
	return id, nil
}

// A display name can change between deliveries. The observer ID, time and
// reported evidence must agree, and the original name stays in the snapshot.
// A merged report is intentionally present in both histories. The candidate
// must match, as must the accepted MAC when recorded (merges since 071).
func (report MACConflictReport) replay(ctx context.Context, tx *sqlx.Tx) (uuid.UUID, error) {
	const query = `
		SELECT NULL::uuid, false AS same_report FROM host_observations a
		WHERE a.host_id = $1 AND a.observation_kind = 'enrichment' AND a.run_id = $2
			AND NOT EXISTS (
				SELECT 1 FROM host_address_candidate_observations o
				JOIN host_address_decisions d USING (host_id, candidate_id)
				WHERE d.action = 'merge' AND o.host_id = a.host_id AND o.run_id = a.run_id
					AND o.observation_kind = a.observation_kind AND o.observer_id = a.observer_id
					AND o.observed_at = a.observed_at
					AND (a.observed_mac IS NULL OR a.observed_mac::text = $5::text)
			)
		UNION ALL
		SELECT c.id, o.observer_id = $3 AND o.observed_at = $4
			AND c.candidate_evidence = jsonb_build_object('mac', $5::text)
		FROM host_address_candidate_observations o
		JOIN host_address_candidates c ON c.host_id = o.host_id AND c.id = o.candidate_id
		WHERE o.host_id = $1 AND o.observation_kind = 'enrichment' AND o.run_id = $2
		ORDER BY same_report LIMIT 1`
	var id uuid.NullUUID
	var same bool
	err := tx.QueryRowContext(ctx, query, report.HostID, report.RunID, report.ObserverID,
		report.ObservedAt, report.MAC).Scan(&id, &same)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, sanitizeDBError("check enrichment replay", err)
	}
	if !same {
		return uuid.Nil, apierrors.ErrConflictWithReason("enrichment", "run already recorded differently")
	}
	return id.UUID, nil
}

func (report MACConflictReport) save(
	ctx context.Context, tx *sqlx.Tx, incumbent string, device *uuid.UUID,
) (uuid.UUID, error) {
	// A relink changes the incumbent identity. Reports from another source
	// or at a different time still belong to the same comparison.
	key := "mac:v1/" + incumbent + "/" + report.MAC
	if device != nil {
		key += "/" + device.String()
	}
	// Read the revision in a new statement after acquiring the host lock.
	// A writer we waited for may have changed and restored the same MAC.
	// Keep the original key for comparisons that predate revision tracking.
	const candidate = `WITH owner AS (
		SELECT COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=$1), 0) AS revision
	), comparison AS (
		SELECT revision, $2::text || CASE WHEN revision=0 THEN '' ELSE '/revision/' || revision END AS evidence_key
		FROM owner
	), inserted AS (
		INSERT INTO host_address_candidates
			(host_id, evidence_key, incumbent_device_id, incumbent_revision, incumbent_evidence, candidate_evidence)
		SELECT $1, evidence_key, $3, revision, jsonb_build_object('mac', $4::text), jsonb_build_object('mac', $5::text)
		FROM comparison
		ON CONFLICT (host_id, evidence_key) DO NOTHING RETURNING id
	)
	SELECT id FROM inserted UNION ALL
	SELECT c.id FROM host_address_candidates c JOIN comparison k USING (evidence_key)
	WHERE c.host_id=$1 AND c.incumbent_revision=k.revision
		AND c.incumbent_device_id IS NOT DISTINCT FROM $3
		AND c.incumbent_evidence = jsonb_build_object('mac', $4::text)
		AND c.candidate_evidence = jsonb_build_object('mac', $5::text)`
	var id uuid.UUID
	err := tx.QueryRowContext(ctx, candidate, report.HostID, key, device, incumbent, report.MAC).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, apierrors.ErrConflictWithReason("host", "stored evidence does not match comparison")
	}
	if err != nil {
		return uuid.Nil, sanitizeDBError("store MAC comparison", err)
	}

	kind := "agent"
	if report.ObserverID.String() == serverObserverID {
		kind = "server"
	}
	const sighting = `INSERT INTO host_address_candidate_observations
		(host_id, candidate_id, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'enrichment', $3, $4, $5, $6, $7)`
	_, err = tx.ExecContext(ctx, sighting, report.HostID, id, report.RunID, kind,
		report.ObserverID, report.ObserverName, report.ObservedAt)
	if err != nil {
		return uuid.Nil, sanitizeDBError("store MAC conflict report", err)
	}
	return id, nil
}
