package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// DeviceObservation identifies the address record and network context of one
// accepted sighting. The host can since have been linked to a different device.
type DeviceObservation struct {
	HostObservation
	HostID            uuid.UUID  `json:"host_id"`
	ObservedNetworkID *uuid.UUID `json:"observed_network_id,omitempty"`
	ObservedNetwork   *string    `json:"observed_network,omitempty"`
	DiscoveryMethod   *string    `json:"discovery_method,omitempty" enums:"icmp,ping,tcp,arp"`
	DiscoveryResponse *string    `json:"discovery_response,omitempty" enums:"arp-response"`
}

// Follow only explicit merges toward their sources. UNION visits each ID once,
// even if a malformed cycle exists. Moves and splits keep histories separate.
const historySources = `::uuid
 UNION
 SELECT m.source_device_id FROM device_merges m JOIN history_devices d ON m.target_device_id=d.id
)`

const deviceHistoryCTE = `WITH RECURSIVE history_devices(id) AS (SELECT $1` + historySources + ","

// A dismissal against a predecessor still applies to the surviving device.
// In the correction and discovery queries the target is the second parameter.
const decisionDevicesCTE = `WITH RECURSIVE history_devices(id) AS (SELECT $2` + historySources

// A linking discovery can predate the assignment itself. Use the recorded
// device ID alone, never a time window or a host's current owner. The final
// key separates addresses seen by the same run at the same instant.
const deviceObservationsSQL = deviceHistoryCTE + `
	sightings AS NOT MATERIALIZED (
		SELECT * FROM host_observations WHERE device_id_at_observation IN (SELECT id FROM history_devices)
	)
	SELECT (SELECT count(*) FROM sightings), COALESCE((SELECT json_agg(page) FROM (
		SELECT host_id, observed_network_id, observed_network::text AS observed_network,
			discovery_method, discovery_response, ` + observationColumns + `
		FROM sightings o
		ORDER BY o.observed_at DESC, run_id DESC, observation_kind, host_id LIMIT $2 OFFSET $3
	) page), '[]'::json)
	FROM devices WHERE id = $1`

// GetDeviceObservations returns retained sightings across addresses, newest first.
func (r *DeviceRepository) GetDeviceObservations(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]DeviceObservation, int64, error) {
	return readDevicePage[DeviceObservation](ctx, r, deviceObservationsSQL, id, offset, limit, "observations")
}

func readDevicePage[T any](
	ctx context.Context, r *DeviceRepository, query string, id uuid.UUID, offset, limit int, resource string,
) (rows []T, total int64, err error) {
	var raw []byte
	err = r.db.QueryRowContext(ctx, query, id, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("device", id.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list device "+resource, err)
	}
	rows = make([]T, 0)
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode device %s: %w", resource, err)
	}
	return rows, total, nil
}
