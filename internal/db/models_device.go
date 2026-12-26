package db

import (
	"time"

	"github.com/google/uuid"
)

// Device is a stable identity record that survives MAC randomization and IP churn.
// Hosts are attached via the hosts.device_id FK.
type Device struct {
	ID        uuid.UUID `db:"id"         json:"id"`
	Name      string    `db:"name"       json:"name"`
	Notes     *string   `db:"notes"      json:"notes,omitempty"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

// DeviceKnownMAC records one MAC address ever seen for a device.
type DeviceKnownMAC struct {
	ID         uuid.UUID `db:"id"          json:"id"`
	DeviceID   uuid.UUID `db:"device_id"   json:"device_id"`
	MACAddress string    `db:"mac_address" json:"mac_address"`
	FirstSeen  time.Time `db:"first_seen"  json:"first_seen"`
	LastSeen   time.Time `db:"last_seen"   json:"last_seen"`
}

// DeviceKnownName records one (name, source) pair ever seen for a device.
// Source is one of: mdns, dns, snmp, netbios, user.
type DeviceKnownName struct {
	ID        uuid.UUID `db:"id"         json:"id"`
	DeviceID  uuid.UUID `db:"device_id"  json:"device_id"`
	Name      string    `db:"name"       json:"name"`
	Source    string    `db:"source"     json:"source" enums:"mdns,dns,snmp,netbios,user"`
	FirstSeen time.Time `db:"first_seen" json:"first_seen"`
	LastSeen  time.Time `db:"last_seen"  json:"last_seen"`
}

// AttachedHostSummary is the lightweight host view embedded in DeviceDetail.
// It contains only the columns populated by listAttachedHosts, and the display
// name — using the full
// Host type would serialize misleading zero values for unscanned fields.
type AttachedHostSummary struct {
	ID        uuid.UUID `json:"id"`
	IPAddress IPAddr    `json:"ip_address"`
	HostName
	MACAddress *MACAddr `json:"mac_address,omitempty"`
	// Hostname is the stored hostname, which may not be the display name.
	Hostname  *string   `json:"hostname,omitempty"`
	Status    string    `json:"status"`
	OSFamily  *string   `json:"os_family,omitempty"`
	Vendor    *string   `json:"vendor,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	// DeviceType is the host's device type; "unknown" when unclassified.
	//nolint:lll // the enum list is one struct tag
	DeviceType string `json:"device_type" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown"`
	// DeviceTypeSource is "inferred", "confirmed" or "manual"; omitted when unclassified.
	DeviceTypeSource *string `json:"device_type_source,omitempty" enums:"inferred,confirmed,manual"`
}

// DeviceDetail is the full device view returned by GET /api/v1/devices/{id}.
type DeviceDetail struct {
	Device
	KnownMACs  []DeviceKnownMAC      `json:"known_macs"`
	KnownNames []DeviceKnownName     `json:"known_names"`
	Hosts      []AttachedHostSummary `json:"hosts"`
}

// DeviceSummary is the lightweight row returned by GET /api/v1/devices.
type DeviceSummary struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	MACCount  int       `json:"mac_count"`
	HostCount int       `json:"host_count"`
}

// CreateDeviceInput holds the fields accepted by POST /api/v1/devices.
type CreateDeviceInput struct {
	Name  string  `json:"name"`
	Notes *string `json:"notes,omitempty"`
}

// UpdateDeviceInput holds the fields accepted by PUT /api/v1/devices/{id}.
// Nil fields are left unchanged (COALESCE semantics in the repository).
type UpdateDeviceInput struct {
	Name  *string `json:"name,omitempty"`
	Notes *string `json:"notes,omitempty"`
}
