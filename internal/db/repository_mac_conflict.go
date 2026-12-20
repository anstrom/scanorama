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

// MACEnrichmentReport is an enrichment observation for an existing inventory
// record. The caller supplies the assigned host and trusted observer identity.
// It must never take these IDs from an untrusted report body.
type MACEnrichmentReport struct {
	HostID       uuid.UUID
	ObservedIP   string
	MAC          string
	RunID        uuid.UUID
	ObserverID   uuid.UUID
	ObserverName string
	ObservedAt   time.Time
}

// MACConflictReport is the same observation submitted to the hold-only writer.
type MACConflictReport = MACEnrichmentReport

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

// Use the same address rules for inventory snapshots and incoming evidence.
func observationIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" || ip.Unmap().IsUnspecified() || ip.Unmap().IsMulticast() {
		return netip.Addr{}
	}
	return ip
}

// An enrichment target must match the address family of the stored host.
func enrichmentAddress(raw string) string {
	ip := observationIP(raw)
	if !ip.IsValid() {
		return ""
	}
	return ip.String()
}

func (report *MACEnrichmentReport) normalize() error {
	report.ObservedIP = enrichmentAddress(report.ObservedIP)
	if report.ObservedIP == "" {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid enrichment address")
	}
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

func (report *MACEnrichmentReport) normalizeObserver() error {
	report.ObserverName = strings.TrimSpace(report.ObserverName)
	if report.ObserverID.String() == serverObserverID {
		report.ObserverName = serverObserverName
	}
	if report.ObserverID == uuid.Nil || report.ObserverName == "" ||
		!utf8.ValidString(report.ObserverName) || strings.ContainsRune(report.ObserverName, 0) {
		return apierrors.NewScanError(apierrors.CodeValidation, "invalid observation source")
	}
	return nil
}

// The target or job supplies the scope and requested method. Only the
// local result can supply a response, even when the scope is unknown.
type reportSource struct {
	kind      string
	networkID *uuid.UUID
	cidr      string
	method    string
	response  string
}

// RecordMACConflict holds conflicting evidence for review without changing
// the host or crediting it with a sighting. It is for enrichment only. Any
// writer accepting enrichment must take this same host lock before checking
// both histories. Discovery and scan run IDs occupy separate namespaces.
func (r *HostRepository) RecordMACConflict(ctx context.Context, report MACEnrichmentReport) (uuid.UUID, error) {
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
	source := reportSource{kind: "enrichment"}
	if previous, err := report.replay(ctx, tx, source); err != nil || previous.Replay {
		if previous.Replay && previous.CandidateID == uuid.Nil {
			return uuid.Nil, apierrors.ErrConflictWithReason("enrichment", "run already accepted")
		}
		return previous.CandidateID, err
	}
	if retired {
		return uuid.Nil, apierrors.ErrNotFoundWithID("host", report.HostID.String())
	}
	if individualMAC(incumbent) == "" || incumbent == report.MAC {
		return uuid.Nil, apierrors.ErrConflictWithReason("host", "no conflicting MAC at this address")
	}
	id, err := report.save(ctx, tx, incumbent, device, source)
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
// Preserve unscoped legacy replays, but a stored scope must match exactly.
func (report MACEnrichmentReport) replay(
	ctx context.Context, tx *sqlx.Tx, source reportSource,
) (MACEnrichmentResult, error) {
	const sameScope = `(observed_network IS NULL OR
			(observed_network_id=$7 AND observed_network=NULLIF($8,'')::cidr))`
	const query = `
		WITH held AS (
			SELECT c.id, d.action, o.observer_id, o.observed_at, c.candidate_evidence,
			       o.observed_ip, ` + sameScope + ` AS same_scope
			FROM host_address_candidate_observations o
			JOIN host_address_candidates c ON c.host_id = o.host_id AND c.id = o.candidate_id
			LEFT JOIN host_address_decisions d ON d.host_id = o.host_id AND d.candidate_id = c.id
			WHERE o.host_id = $1 AND o.observation_kind = 'enrichment' AND o.run_id = $2
		), accepted AS (
			SELECT observer_id, observed_at, observed_mac, observed_ip, ` + sameScope + ` AS same_scope
			FROM host_observations
			WHERE host_id = $1 AND observation_kind = 'enrichment' AND run_id = $2
		)
		SELECT h.id, COALESCE(
			(h.id IS NULL OR (h.observer_id=$3 AND h.observed_at=$4
				AND (h.observed_ip IS NULL OR h.observed_ip=$6::inet)
				AND h.same_scope
				AND h.candidate_evidence=jsonb_build_object('mac', $5::text)))
			AND (a.observer_id IS NULL OR (a.observer_id=$3 AND a.observed_at=$4 AND a.observed_ip=$6::inet
				AND a.same_scope
				AND (a.observed_mac::text=$5 OR (a.observed_mac IS NULL AND h.action='merge'))))
			AND (h.id IS NULL OR a.observer_id IS NULL OR h.action='merge'), false)
		FROM held h FULL JOIN accepted a ON true`
	var id uuid.NullUUID
	var same bool
	err := tx.QueryRowContext(ctx, query, report.HostID, report.RunID, report.ObserverID,
		report.ObservedAt, report.MAC, report.ObservedIP, source.networkID, source.cidr).Scan(&id, &same)
	if errors.Is(err, sql.ErrNoRows) {
		return MACEnrichmentResult{}, nil
	}
	if err != nil {
		return MACEnrichmentResult{}, sanitizeDBError("check enrichment replay", err)
	}
	if !same {
		return MACEnrichmentResult{}, apierrors.ErrConflictWithReason("enrichment", "run already recorded differently")
	}
	return MACEnrichmentResult{CandidateID: id.UUID, Replay: true}, nil
}

func (report MACEnrichmentReport) observerKind() string {
	if report.ObserverID.String() == serverObserverID {
		return "server"
	}
	return "agent"
}

func (report MACEnrichmentReport) save(
	ctx context.Context, tx *sqlx.Tx, incumbent string, device *uuid.UUID, source reportSource,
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
		WHERE NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=$6::inet)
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
	err := tx.QueryRowContext(ctx, candidate, report.HostID, key, device, incumbent, report.MAC, report.ObservedIP).
		Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, apierrors.ErrConflictWithReason("host", "address or stored evidence needs review")
	}
	if err != nil {
		return uuid.Nil, sanitizeDBError("store MAC comparison", err)
	}

	const sighting = `INSERT INTO host_address_candidate_observations
		(host_id, candidate_id, observation_kind, run_id, observer_kind, observer_id, observer_name,
		 observed_at, observed_ip, observed_network_id, observed_network, discovery_method, discovery_response)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11,'')::cidr,NULLIF($12,''),NULLIF($13,''))`
	_, err = tx.ExecContext(ctx, sighting, report.HostID, id, source.kind, report.RunID,
		report.observerKind(), report.ObserverID, report.ObserverName, report.ObservedAt, report.ObservedIP,
		source.networkID, source.cidr, source.method, source.response)
	if err != nil {
		return uuid.Nil, sanitizeDBError("store MAC conflict report", err)
	}
	return id, nil
}
