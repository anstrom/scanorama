package db

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// DeviceServiceRecord describes an open port on a scan attributed to this device.
type DeviceServiceRecord struct {
	RecordedDeviceID uuid.UUID `json:"recorded_device_id"`
	HostID           uuid.UUID `json:"host_id"`
	RunID            uuid.UUID `json:"run_id"`
	ObservedIP       string    `json:"observed_ip"`
	ObservedAt       time.Time `json:"observed_at"`
	ObserverName     string    `json:"observer_name"`
	ObserverKind     string    `json:"observer_kind" enums:"server,agent"`
	Port             int       `json:"port"`
	Protocol         *string   `json:"protocol,omitempty"`
	ServiceName      *string   `json:"service_name,omitempty"`
	ServiceProduct   *string   `json:"service_product,omitempty"`
	ServiceVersion   *string   `json:"service_version,omitempty"`
}

// One scan may cover multiple devices and one host may change owners between
// scans. Both keys must match the sighting that recorded the device.
const deviceServiceHistorySQL = deviceHistoryCTE + `
 services AS NOT MATERIALIZED (
  SELECT o.device_id_at_observation AS recorded_device_id, o.host_id, o.run_id, host(o.observed_ip) AS observed_ip,
   o.observed_at, o.observer_name, o.observer_kind,
   p.port, p.protocol, p.service_name, p.service_product, p.service_version, p.id
  FROM host_observations o
  JOIN port_scans p ON p.job_id = o.run_id AND p.host_id = o.host_id
  WHERE o.device_id_at_observation IN (SELECT id FROM history_devices)
   AND o.observation_kind = 'scan' AND p.state = 'open'
 )
 SELECT (SELECT count(*) FROM services), COALESCE((SELECT json_agg(page) FROM (
  SELECT recorded_device_id, host_id, run_id, observed_ip, observed_at, observer_name, observer_kind,
   port, protocol, service_name, service_product, service_version
  FROM services
  ORDER BY observed_at DESC, run_id DESC, host_id, port, protocol, id LIMIT $2 OFFSET $3
 ) page), '[]'::json)
 FROM devices WHERE id = $1`

// GetDeviceServiceHistory lists retained open ports across addresses, newest scan first.
func (r *DeviceRepository) GetDeviceServiceHistory(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]DeviceServiceRecord, int64, error) {
	return readDevicePage[DeviceServiceRecord](ctx, r, deviceServiceHistorySQL, id, offset, limit, "service history")
}
