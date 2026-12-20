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

// HostObservation is a sighting of an address. Only RunAvailable is computed
// at read time. Names, MACs and device links belong to the original observation.
type HostObservation struct {
	ObserverID            uuid.UUID  `json:"observer_id"`
	ObserverKind          string     `json:"observer_kind" enums:"server,agent"`
	ObserverName          string     `json:"observer_name"`
	ObservedAt            time.Time  `json:"observed_at"`
	RecordedAt            time.Time  `json:"recorded_at"`
	ObservationKind       string     `json:"observation_kind" enums:"discovery,scan,enrichment"`
	RunID                 uuid.UUID  `json:"run_id"`
	RunAvailable          bool       `json:"run_available"`
	ObservedIP            string     `json:"observed_ip"`
	ObservedMAC           *string    `json:"observed_mac" extensions:"x-nullable"`
	DeviceIDAtObservation *uuid.UUID `json:"device_id_at_observation" extensions:"x-nullable"`
}

// HostObservationHistory includes summaries independent of the page requested.
type HostObservationHistory struct {
	Data              []HostObservation `json:"data"`
	Total             int64             `json:"total"`
	FirstDiscoveredBy *HostObservation  `json:"first_discovered_by"`
	LastObservedBy    *HostObservation  `json:"last_observed_by"`
	LastEnrichedBy    *HostObservation  `json:"last_enriched_by"`
}

// Both histories show the original snapshot and check run availability at read time.
const observationColumns = `observer_id, observer_kind, observer_name, recorded_at,
	to_char(observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS observed_at,
	observation_kind, run_id, host(observed_ip) AS observed_ip,
	observed_mac::text AS observed_mac, device_id_at_observation,
	CASE observation_kind
		WHEN 'discovery' THEN EXISTS (SELECT 1 FROM discovery_jobs WHERE id = o.run_id)
		WHEN 'scan' THEN EXISTS (SELECT 1 FROM scan_jobs WHERE id = o.run_id)
		ELSE false
	END AS run_available`

// Keep the summaries, count and page on one snapshot. Inlining the CTE lets
// PostgreSQL use the history index and only check job links for selected rows.
const hostObservationHistorySQL = `
	WITH sightings AS NOT MATERIALIZED (
		SELECT observed_at AS sort_time, created_host, ` + observationColumns + `
		FROM host_observations o WHERE host_id = $1
	)
	SELECT json_build_object(
		'total', (SELECT count(*) FROM sightings),
		'first_discovered_by', (SELECT row_to_json(discovery_row) FROM (
			SELECT * FROM sightings WHERE created_host AND observation_kind = 'discovery'
		) discovery_row),
		'last_observed_by', (SELECT row_to_json(latest) FROM (
			SELECT * FROM sightings ORDER BY sort_time DESC, run_id DESC, observation_kind LIMIT 1
		) latest),
		'last_enriched_by', (SELECT row_to_json(enrichment) FROM (
			SELECT * FROM sightings WHERE observation_kind = 'enrichment'
			ORDER BY sort_time DESC, run_id DESC LIMIT 1
		) enrichment),
		'data', COALESCE((SELECT json_agg(page) FROM (
			SELECT * FROM sightings ORDER BY sort_time DESC, run_id DESC, observation_kind LIMIT $2 OFFSET $3
		) page), '[]'::json)
	) FROM hosts WHERE id = $1`

// GetHostObservations returns history for this address record, even if it has
// since been relinked. A missing host is distinct from an unobserved one.
func (r *HostRepository) GetHostObservations(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) (*HostObservationHistory, error) {
	var raw []byte
	err := r.db.QueryRowContext(ctx, hostObservationHistorySQL, hostID, limit, offset).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, sanitizeDBError("get host observations", err)
	}
	var history HostObservationHistory
	if err := json.Unmarshal(raw, &history); err != nil {
		return nil, fmt.Errorf("decode host observations: %w", err)
	}
	return &history, nil
}

// The server is one logical observer scoped to this inventory. Its reserved
// ID survives restarts and hostname changes. It is not a worker or machine ID.
const (
	serverObserverID   = "00000000-0000-0000-0000-000000000001"
	serverObserverName = "Scanorama server"
	serverObserverSQL  = `'server', '` + serverObserverID + `'::uuid, '` + serverObserverName + `'`
)

// ServerScanSighting captures identity from the host write, before any later relink.
type ServerScanSighting struct {
	HostID     uuid.UUID  `json:"host_id"`
	ObservedIP string     `json:"observed_ip"`
	ObservedAt time.Time  `json:"observed_at"`
	DeviceID   *uuid.UUID `json:"device_id"`
}

// RecordServerScans saves positive local results in one batch. A repeated run
// cannot overwrite the device, time or address from its first report.
// Lock surviving host keys through insertion so deletion of one host cannot
// invalidate the foreign key and discard the rest of the batch.
func (r *HostRepository) RecordServerScans(ctx context.Context, runID uuid.UUID, sightings []ServerScanSighting) error {
	if runID == uuid.Nil || len(sightings) == 0 {
		return nil
	}
	const query = `
		INSERT INTO host_observations (host_id, observed_ip, device_id_at_observation,
			observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		SELECT s.host_id, s.observed_ip, s.device_id, 'scan', $1, ` + serverObserverSQL + `, observed_at
		FROM jsonb_to_recordset($2::jsonb) AS s(host_id uuid, observed_ip inet, device_id uuid, observed_at timestamptz)
		JOIN hosts h ON h.id = s.host_id
		FOR KEY SHARE OF h
		ON CONFLICT (host_id, observation_kind, run_id) DO NOTHING`
	batch, err := json.Marshal(sightings)
	if err != nil {
		return fmt.Errorf("encode scan observations: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, query, runID, batch); err != nil {
		return sanitizeDBError("record scan observations", err)
	}
	return nil
}
