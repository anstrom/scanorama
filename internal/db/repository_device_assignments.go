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

// AssignmentReport identifies one discovery sighting as recorded when the link was made.
type AssignmentReport struct {
	RunID           uuid.UUID `json:"run_id"`
	ObservedIP      string    `json:"observed_ip"`
	ObserverName    string    `json:"observer_name"`
	ObservedAt      time.Time `json:"observed_at"`
	DiscoveryMethod string    `json:"discovery_method" enums:"icmp,ping,tcp,arp"`
}

// AutomaticDeviceLink explains the original association. The two reports
// share an observer and network, even if the observer was renamed.
type AutomaticDeviceLink struct {
	Reason            string           `json:"reason" enums:"discovery_mac_match"`
	PriorAssignmentID uuid.UUID        `json:"prior_assignment_id"`
	ObservedMAC       string           `json:"observed_mac"`
	ObservedNetworkID uuid.UUID        `json:"observed_network_id"`
	ObservedNetwork   string           `json:"observed_network"`
	ObserverKind      string           `json:"observer_kind" enums:"server,agent"`
	ObserverID        uuid.UUID        `json:"observer_id"`
	PriorReport       AssignmentReport `json:"prior_report"`
	Report            AssignmentReport `json:"report"`
	RecordedAt        time.Time        `json:"recorded_at"`
}

// DeviceAddressAssignment is one uninterrupted inventory link. A missing
// LinkedAt means the link already existed when tracking started.
type DeviceAddressAssignment struct {
	RecordedDeviceID uuid.UUID `json:"recorded_device_id"`
	// Only a current assignment can be reviewed. Zero is a valid initial revision.
	IdentityRevision *int64              `json:"identity_revision,omitempty"`
	CurrentMAC       *string             `json:"current_mac,omitempty"`
	ID               uuid.UUID           `json:"id"`
	HostID           uuid.UUID           `json:"host_id"`
	IPAddress        string              `json:"ip_address"`
	Networks         []AssignmentNetwork `json:"networks"`
	RecordedAt       time.Time           `json:"recorded_at"`
	LinkedAt         *time.Time          `json:"linked_at,omitempty"`
	EndedAt          *time.Time          `json:"ended_at,omitempty"`

	EndReason string `json:"end_reason,omitempty" enums:"detached,reassigned,retired,address_changed,host_deleted"`

	FirstObservedAt *time.Time           `json:"first_observed_at,omitempty"`
	LastObservedAt  *time.Time           `json:"last_observed_at,omitempty"`
	HostAvailable   bool                 `json:"host_available"`
	AutomaticLink   *AutomaticDeviceLink `json:"automatic_link,omitempty"`
}

// Page before looking up observations. Only accepted sightings explicitly
// attributed to this device and address during the tracked interval count.
// A detached host may now describe a different device, so only link to a
// matching current host or the record retired at this exact boundary.
const deviceAssignmentsSQL = deviceHistoryCTE + `
	page AS (
		SELECT * FROM device_address_assignments WHERE device_id IN (SELECT id FROM history_devices)
		ORDER BY (ended_at IS NULL) DESC, recorded_at DESC, id LIMIT $2 OFFSET $3
	)
	SELECT (SELECT count(*) FROM device_address_assignments WHERE device_id IN (SELECT id FROM history_devices)),
		COALESCE((SELECT json_agg(json_build_object(
			'recorded_device_id', a.device_id,
			'id', a.id, 'host_id', a.host_id, 'ip_address', abbrev(a.ip_address), 'networks', a.networks,
			'recorded_at', to_char(a.recorded_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'linked_at', to_char(a.linked_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'ended_at', to_char(a.ended_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'end_reason', a.end_reason, 'host_available', h.id IS NOT NULL,
			'identity_revision', CASE WHEN a.device_id=$1 AND a.ended_at IS NULL AND h.id IS NOT NULL
				THEN COALESCE(v.revision,0) END,
            'current_mac', CASE WHEN a.device_id=$1 AND a.ended_at IS NULL THEN h.mac_address::text END,
            'automatic_link', CASE WHEN prior.id IS NOT NULL THEN json_build_object(
				'reason', e.reason, 'prior_assignment_id', prior.id, 'observed_mac', e.observed_mac,
				'observed_network_id', e.observed_network_id, 'observed_network', e.observed_network::text,
				'observer_kind', e.observer_kind, 'observer_id', e.observer_id,
				'recorded_at', to_char(e.recorded_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
				'prior_report', json_build_object(
					'run_id', e.prior_run_id, 'observed_ip', host(prior.ip_address),
					'observer_name', e.prior_observer_name,
					'discovery_method', e.prior_method,
					'observed_at', to_char(e.prior_observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')),
				'report', json_build_object(
					'run_id', e.run_id, 'observed_ip', host(a.ip_address),
					'observer_name', e.observer_name,
					'discovery_method', e.method,
					'observed_at', to_char(e.observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
			) END,
			'first_observed_at', to_char(o.first_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
			'last_observed_at', to_char(o.last_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
		) ORDER BY (a.ended_at IS NULL) DESC, a.recorded_at DESC, a.id)
		FROM page a LEFT JOIN hosts h ON h.id=a.host_id AND h.device_id=a.device_id AND h.ip_address=a.ip_address
			AND ((a.ended_at IS NULL AND h.retired_at IS NULL) OR (a.end_reason='retired' AND h.retired_at=a.ended_at))
		LEFT JOIN host_address_revisions v ON v.host_id=h.id
		LEFT JOIN device_assignment_evidence e ON e.assignment_id=a.id
		LEFT JOIN device_address_assignments prior ON prior.id=e.prior_assignment_id AND prior.device_id=a.device_id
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
