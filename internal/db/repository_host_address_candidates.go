package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostAddressReport identifies the source of one held observation. Its name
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
	ID                uuid.UUID         `json:"id"`
	IPAddress         string            `json:"ip_address"`
	IncumbentMAC      string            `json:"incumbent_mac"`
	CandidateMAC      string            `json:"candidate_mac"`
	IncumbentDeviceID *uuid.UUID        `json:"incumbent_device_id,omitempty"`
	IncumbentChanged  bool              `json:"incumbent_changed"`
	ReportCount       int64             `json:"report_count"`
	FirstReport       HostAddressReport `json:"first_report"`
	LatestReport      HostAddressReport `json:"latest_report"`
}

// Page comparisons, not individual reports. Count and page share a snapshot.
// Use opposite ends of the same ordering for the two source records, even
// when observer clocks agree or a report arrives late.
const hostAddressCandidatesSQL = `
	WITH reports AS NOT MATERIALIZED (
		SELECT candidate_id, observation_kind, run_id, observed_at,
			json_build_object(
				'observation_kind', observation_kind, 'run_id', run_id,
				'observer_kind', observer_kind, 'observer_id', observer_id, 'observer_name', observer_name,
				'observed_at', to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
			) AS report
		FROM host_address_candidate_observations
		WHERE host_id = $1 AND observed_at >= TIMESTAMPTZ '0001-01-01 00:00:00+00'
			AND observed_at < TIMESTAMPTZ '10000-01-01 00:00:00+00'
	), pending AS (
		SELECT c.id, c.incumbent_device_id, c.incumbent_evidence->>'mac' AS incumbent_mac,
			c.candidate_evidence->>'mac' AS candidate_mac, count(*) AS report_count, max(o.observed_at) AS latest
		FROM host_address_candidates c
		JOIN hosts owner ON owner.id = c.host_id AND owner.retired_at IS NULL
		JOIN reports o ON o.candidate_id = c.id
		WHERE c.host_id = $1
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
			'id', p.id, 'ip_address', host(h.ip_address), 'incumbent_device_id', p.incumbent_device_id,
			'incumbent_mac', p.incumbent_mac, 'candidate_mac', p.candidate_mac,
			'incumbent_changed', h.device_id IS DISTINCT FROM p.incumbent_device_id
				OR h.mac_address::text IS DISTINCT FROM p.incumbent_mac,
			'report_count', p.report_count,
			'first_report', (SELECT r.report FROM reports r WHERE r.candidate_id = p.id
				ORDER BY observed_at, run_id DESC, observation_kind DESC LIMIT 1),
			'latest_report', (SELECT r.report FROM reports r WHERE r.candidate_id = p.id
				ORDER BY observed_at DESC, run_id, observation_kind LIMIT 1)
		) ORDER BY p.latest DESC, p.id) FROM page p
	), '[]'::json)
	FROM hosts h WHERE h.id = $1`

// GetHostAddressCandidates returns unresolved MAC comparisons for a current
// host. A retired host has no pending review, even if its IP is in use again.
func (r *HostRepository) GetHostAddressCandidates(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostAddressCandidate, int64, error) {
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, hostAddressCandidatesSQL, hostID, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list host address candidates", err)
	}
	candidates := make([]HostAddressCandidate, 0)
	if err := json.Unmarshal(raw, &candidates); err != nil {
		return nil, 0, fmt.Errorf("decode host address candidates: %w", err)
	}
	return candidates, total, nil
}
