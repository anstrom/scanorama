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

// AssignmentNetwork is a snapshot of a network containing the IP when the link was recorded.
type AssignmentNetwork struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	CIDR string    `json:"cidr"`
}

// DeviceAddressAssignment is one uninterrupted inventory link. A missing
// LinkedAt means the link already existed when tracking started.
type DeviceAddressAssignment struct {
	ID         uuid.UUID           `json:"id"`
	HostID     uuid.UUID           `json:"host_id"`
	IPAddress  string              `json:"ip_address"`
	Networks   []AssignmentNetwork `json:"networks"`
	RecordedAt time.Time           `json:"recorded_at"`
	LinkedAt   *time.Time          `json:"linked_at,omitempty"`
	EndedAt    *time.Time          `json:"ended_at,omitempty"`

	EndReason string `json:"end_reason,omitempty" enums:"detached,reassigned,retired,address_changed,host_deleted"`

	FirstObservedAt *time.Time `json:"first_observed_at,omitempty"`
	LastObservedAt  *time.Time `json:"last_observed_at,omitempty"`
	HostAvailable   bool       `json:"host_available"`
}

// Page before looking up observations. Only accepted sightings explicitly
// attributed to this device and address during the tracked interval count.
// A detached host may now describe a different device, so only link to a
// matching current host or the record retired at this exact boundary.
const deviceAssignmentsSQL = `
	WITH page AS (
		SELECT * FROM device_address_assignments WHERE device_id=$1
		ORDER BY (ended_at IS NULL) DESC, recorded_at DESC, id LIMIT $2 OFFSET $3
	)
	SELECT (SELECT count(*) FROM device_address_assignments WHERE device_id=d.id),
		COALESCE((SELECT json_agg(json_build_object(
			'id', a.id, 'host_id', a.host_id, 'ip_address', abbrev(a.ip_address), 'networks', a.networks,
			'recorded_at', to_char(a.recorded_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'linked_at', to_char(a.linked_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'ended_at', to_char(a.ended_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'end_reason', a.end_reason, 'host_available', h.id IS NOT NULL,
			'first_observed_at', to_char(o.first_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'last_observed_at', to_char(o.last_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
		) ORDER BY (a.ended_at IS NULL) DESC, a.recorded_at DESC, a.id)
		FROM page a LEFT JOIN hosts h ON h.id=a.host_id AND h.device_id=a.device_id AND h.ip_address=a.ip_address
			AND ((a.ended_at IS NULL AND h.retired_at IS NULL) OR (a.end_reason='retired' AND h.retired_at=a.ended_at))
		CROSS JOIN LATERAL (
			SELECT min(observed_at) AS first_at, max(observed_at) AS last_at FROM host_observations
			WHERE host_id=a.host_id AND device_id_at_observation=a.device_id AND observed_ip=a.ip_address
				AND observed_at >= COALESCE(a.linked_at, a.recorded_at)
				AND observed_at < COALESCE(a.ended_at, 'infinity'::timestamptz)
				AND observed_at < TIMESTAMPTZ '10000-01-01 00:00:00+00'
		) o), '[]'::json)
	FROM devices d WHERE d.id=$1`

// GetDeviceAssignments returns current links first, then past links, newest recorded first in each group.
func (r *DeviceRepository) GetDeviceAssignments(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]DeviceAddressAssignment, int64, error) {
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, deviceAssignmentsSQL, id, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("device", id.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list device assignments", err)
	}
	rows := make([]DeviceAddressAssignment, 0)
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode device assignments: %w", err)
	}
	return rows, total, nil
}
