package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

// HostAddressReport identifies the source of one observation. Its name
// belongs to that report, independent of later changes to the observer.
type HostAddressReport struct {
	ObservationKind string    `json:"observation_kind" enums:"discovery,scan,enrichment"`
	RunID           uuid.UUID `json:"run_id"`
	ObserverKind    string    `json:"observer_kind" enums:"server,agent"`
	ObserverID      uuid.UUID `json:"observer_id"`
	ObserverName    string    `json:"observer_name"`
	ObservedAt      time.Time `json:"observed_at"`
}

// HostAddressCandidate compares MACs at the time of the conflict. The
// incumbent may since have acquired another MAC or device link.
type HostAddressCandidate struct {
	ReplaceAvailable      bool               `json:"replace_available"`
	ReplaceVendor         string             `json:"replace_vendor,omitempty"`
	MergeAvailable        bool               `json:"merge_available"`
	IncumbentVendor       string             `json:"incumbent_vendor,omitempty"`
	MergeVendor           string             `json:"merge_vendor,omitempty"`
	EvidenceVersion       string             `json:"evidence_version,omitempty"`
	ID                    uuid.UUID          `json:"id"`
	IPAddress             string             `json:"ip_address"`
	IncumbentMAC          string             `json:"incumbent_mac"`
	CandidateMAC          string             `json:"candidate_mac"`
	IncumbentDeviceID     *uuid.UUID         `json:"incumbent_device_id,omitempty"`
	IncumbentChanged      bool               `json:"incumbent_changed"`
	ReportCount           int64              `json:"report_count"`
	FirstReport           HostAddressReport  `json:"first_report"`
	LatestReport          HostAddressReport  `json:"latest_report"`
	IncumbentFirstReport  *HostAddressReport `json:"incumbent_first_report,omitempty"`
	IncumbentLatestReport *HostAddressReport `json:"incumbent_latest_report,omitempty"`
}

const reviewableReportTime = `observed_at >= TIMESTAMPTZ '0001-01-01 00:00:00+00'
			AND observed_at < TIMESTAMPTZ '10000-01-01 00:00:00+00'`

const addressReportJSON = `json_build_object(
				'observation_kind', observation_kind, 'run_id', run_id,
				'observer_kind', observer_kind, 'observer_id', observer_id, 'observer_name', observer_name,
				'observed_at', to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
			)`

// Page comparisons, not individual reports. Count and page share a snapshot.
// Use opposite ends of the same ordering for the two source records, even
// when observer clocks agree or a report arrives late.
const hostAddressCandidatesSQL = `
	WITH reports AS NOT MATERIALIZED (
		SELECT candidate_id, observation_kind, run_id, observed_at, observed_ip,
			` + addressReportJSON + ` AS report
		FROM host_address_candidate_observations
		WHERE host_id = $1 AND ` + reviewableReportTime + `
	), accepted AS NOT MATERIALIZED (
		SELECT observation_kind, run_id, observed_at, ` + addressReportJSON + ` AS report
		FROM host_observations a JOIN hosts h ON h.id = a.host_id
		WHERE a.host_id = $1 AND a.observed_ip = h.ip_address AND a.observed_mac = h.mac_address
			AND ` + reviewableReportTime + `
	), pending AS (
		SELECT c.id, c.incumbent_device_id, c.incumbent_revision, c.evidence_key,
			bool_or(o.observed_ip IS NOT NULL AND o.observed_ip <> owner.ip_address) AS address_changed,
			bool_and(o.observation_kind IN ('discovery','enrichment')) AS supported_reports,
			c.incumbent_evidence - 'mac' = '{}'::jsonb AND c.candidate_evidence - 'mac' = '{}'::jsonb AS mac_only,
			c.incumbent_evidence->>'mac' AS incumbent_mac,
			c.candidate_evidence->>'mac' AS candidate_mac, count(*) AS report_count, max(o.observed_at) AS latest
		FROM host_address_candidates c
		JOIN hosts owner ON owner.id = c.host_id AND owner.retired_at IS NULL
		JOIN reports o ON o.candidate_id = c.id
		WHERE c.host_id = $1 AND ($4::uuid IS NULL OR c.id = $4)
			AND c.incumbent_evidence->>'mac' ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
			AND c.candidate_evidence->>'mac' ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
			AND c.incumbent_evidence->>'mac' <> c.candidate_evidence->>'mac'
			AND NOT EXISTS (
				SELECT 1 FROM host_address_decisions d WHERE d.host_id = c.host_id
					AND (d.candidate_id = c.id OR d.evidence_key = c.evidence_key)
			)
		GROUP BY c.host_id, c.id
	), page AS (
		SELECT * FROM pending ORDER BY latest DESC, id LIMIT $2 OFFSET $3
	)
	SELECT (SELECT count(*) FROM pending), COALESCE((
		SELECT json_agg(json_build_object(
			'key', p.evidence_key, 'mac_only', p.mac_only,
			'incumbent_vendor', h.vendor,
			'unclaimed', NOT claims.any_device,
			'can_merge', p.supported_reports AND NOT EXISTS (
				SELECT 1 FROM reports r JOIN host_observations a
					ON a.host_id=$1 AND a.observation_kind=r.observation_kind AND a.run_id=r.run_id
				WHERE r.candidate_id=p.id
			) AND NOT claims.other_device,
			'id', p.id, 'ip_address', host(h.ip_address), 'incumbent_device_id', p.incumbent_device_id,
			'incumbent_mac', p.incumbent_mac, 'candidate_mac', p.candidate_mac,
			'incumbent_changed', p.address_changed OR COALESCE(rev.revision, 0) <> p.incumbent_revision
				OR h.device_id IS DISTINCT FROM p.incumbent_device_id
				OR h.mac_address::text IS DISTINCT FROM p.incumbent_mac,
			'report_count', p.report_count,
			'incumbent_first_report', (SELECT report FROM accepted
				ORDER BY observed_at, run_id, observation_kind DESC LIMIT 1),
			'incumbent_latest_report', (SELECT report FROM accepted
				ORDER BY observed_at DESC, run_id DESC, observation_kind LIMIT 1),
			'first_report', (SELECT r.report FROM reports r WHERE r.candidate_id = p.id
				ORDER BY observed_at, run_id DESC, observation_kind DESC LIMIT 1),
			'latest_report', (SELECT r.report FROM reports r WHERE r.candidate_id = p.id
				ORDER BY observed_at DESC, run_id, observation_kind LIMIT 1)
		) ORDER BY p.latest DESC, p.id) FROM page p
		CROSS JOIN LATERAL (
			SELECT count(*) > 0 AS any_device,
				count(*) FILTER (WHERE owner.device_id IS DISTINCT FROM h.device_id) > 0 AS other_device
			FROM (
				SELECT device_id FROM device_known_macs WHERE mac_address = p.candidate_mac::macaddr
				UNION ALL
				SELECT device_id FROM hosts WHERE mac_address = p.candidate_mac::macaddr
					AND retired_at IS NULL AND device_id IS NOT NULL
			) owner
		) claims
	), '[]'::json)
	FROM hosts h LEFT JOIN host_address_revisions rev ON rev.host_id=h.id WHERE h.id = $1`

// GetHostAddressCandidates returns unresolved MAC comparisons for a current
// host. A retired host has no pending review, even if its IP is in use again.
func (r *HostRepository) GetHostAddressCandidates(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostAddressCandidate, int64, error) {
	return addressCandidates(ctx, r.db, hostID, nil, offset, limit)
}

// List and decide use the same ordering, snapshots and eligibility rules.
// Only offer a decision when both evidence objects are fully displayed.
func addressCandidates(
	ctx context.Context, q sqlx.QueryerContext, hostID uuid.UUID, candidateID *uuid.UUID, offset, limit int,
) ([]HostAddressCandidate, int64, error) {
	var total int64
	var raw []byte
	err := q.QueryRowxContext(ctx, hostAddressCandidatesSQL, hostID, limit, offset, candidateID).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list host address candidates", err)
	}
	var rows []struct {
		HostAddressCandidate
		Key       string `json:"key"`
		MACOnly   bool   `json:"mac_only"`
		Unclaimed bool   `json:"unclaimed"`
		CanMerge  bool   `json:"can_merge"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode host address candidates: %w", err)
	}
	candidates := make([]HostAddressCandidate, len(rows))
	for i := range rows {
		row := &rows[i]
		candidates[i] = row.HostAddressCandidate
		if row.IncumbentChanged {
			// The accepted reports describe the current identity, not this past comparison.
			candidates[i].IncumbentFirstReport = nil
			candidates[i].IncumbentLatestReport = nil
			continue
		}
		if !row.MACOnly || individualMAC(row.IncumbentMAC) == "" ||
			individualMAC(row.CandidateMAC) == "" {
			continue
		}
		if row.CanMerge {
			// Merge already excludes claims by other devices. A replacement
			// must also be distinct from the incumbent's known addresses.
			if row.Unclaimed {
				candidates[i].ReplaceAvailable = true
				candidates[i].ReplaceVendor = oui.VendorFor(row.CandidateMAC)
			}
			candidates[i].MergeAvailable = true
			candidates[i].MergeVendor = row.IncumbentVendor
			if row.IncumbentVendor == "" || row.IncumbentVendor == oui.VendorFor(row.IncumbentMAC) {
				candidates[i].MergeVendor = oui.VendorFor(row.CandidateMAC)
			}
		}
		snapshot, err := json.Marshal(struct {
			HostID    uuid.UUID
			Key       string
			Candidate HostAddressCandidate
		}{hostID, row.Key, candidates[i]})
		if err != nil {
			return nil, 0, fmt.Errorf("encode address comparison: %w", err)
		}
		candidates[i].EvidenceVersion = fmt.Sprintf("%x", sha256.Sum256(snapshot))
	}
	return candidates, total, nil
}
