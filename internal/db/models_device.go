package db

import (
	"time"

	"github.com/google/uuid"
)

// Device is a stable identity record that survives MAC randomization and IP churn.
// Hosts are attached via the hosts.device_id FK.
type Device struct {
	MergedIntoDeviceID *uuid.UUID `json:"merged_into_device_id,omitempty"`
	HoldsMergedHistory bool       `json:"holds_merged_history,omitempty"`
	ID                 uuid.UUID  `db:"id"         json:"id"`
	Name               string     `db:"name"       json:"name"`
	Notes              *string    `db:"notes"      json:"notes,omitempty"`
	CreatedAt          time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt          time.Time  `db:"updated_at" json:"updated_at"`
	Tags               []string   `json:"tags"`
	//nolint:lll // Swagger enum list
	ManualDeviceType       *string `json:"manual_device_type,omitempty" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown"`
	ManualDeviceTypeReason *string `json:"manual_device_type_reason,omitempty" maxLength:"500"`
	//nolint:lll // Swagger enum list
	ManualOSFamily  *string `json:"manual_os_family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
	ManualOSName    *string `json:"manual_os_name,omitempty" maxLength:"100"`
	ManualOSVersion *string `json:"manual_os_version,omitempty" maxLength:"100"`
	ManualOSReason  *string `json:"manual_os_reason,omitempty" maxLength:"500"`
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

// DeviceSuggestion is a low-confidence host↔device match candidate produced by
// device matching and surfaced to the user for accept/dismiss.
type DeviceSuggestion struct {
	ID               uuid.UUID `db:"id"                json:"id"`
	HostID           uuid.UUID `db:"host_id"           json:"host_id"`
	DeviceID         uuid.UUID `db:"device_id"         json:"device_id"`
	DeviceName       string    `db:"device_name" json:"device_name"`
	ConfidenceScore  int       `db:"confidence_score"  json:"confidence_score"`
	ConfidenceReason *string   `db:"confidence_reason" json:"confidence_reason,omitempty"`
	Dismissed        bool      `db:"dismissed"         json:"dismissed"`
	CreatedAt        time.Time `db:"created_at"        json:"created_at"`
}

// AttachedHostSummary is the lightweight host view embedded in DeviceDetail.
// It contains only the columns populated by listAttachedHosts — using the full
// Host type would serialize misleading zero values for unscanned fields.
type AttachedHostSummary struct {
	// StoredIP preserves a legacy prefix for display. When present, ip_address is empty.
	StoredIP   string    `json:"stored_ip,omitempty"`
	ID         uuid.UUID `json:"id"`
	IPAddress  IPAddr    `json:"ip_address"`
	MACAddress *MACAddr  `json:"mac_address,omitempty"`
	Hostname   *string   `json:"hostname,omitempty"`
	Status     string    `json:"status"`
	OSFamily   *string   `json:"os_family,omitempty"`
	Vendor     *string   `json:"vendor,omitempty"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
	// DeviceType is the host's device type; "unknown" when unclassified.
	//nolint:lll // the enum list is one struct tag
	DeviceType string `json:"device_type" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown"`
	// DeviceTypeSource is "inferred" or "manual"; omitted when unclassified.
	DeviceTypeSource *string `json:"device_type_source,omitempty" enums:"inferred,manual"`
}

// DeviceDetail is the full device view returned by GET /api/v1/devices/{id}.
type DeviceDetail struct {
	Device
	KnownMACs  []DeviceKnownMAC      `json:"known_macs"`
	KnownNames []DeviceKnownName     `json:"known_names"`
	Hosts      []AttachedHostSummary `json:"hosts"`
}

// DeviceAddress describes one current host. Its observed MAC need not be claimed by the device.
type DeviceAddress struct {
	DeviceType string `json:"device_type,omitempty"`
	Address    string `json:"address"`
	MAC        string `json:"mac,omitempty"`
	Vendor     string `json:"vendor,omitempty"`
}

// DeviceSummary is the lightweight row returned by GET /api/v1/devices.
type DeviceSummary struct {
	Addresses []DeviceAddress `json:"addresses"`
	ID        uuid.UUID       `json:"id"`
	Name      string          `json:"name"`
	MACCount  int             `json:"mac_count"`
	HostCount int             `json:"host_count"`
	Tags      []string        `json:"tags"`
	//nolint:lll // Swagger enum list
	ManualDeviceType *string `json:"manual_device_type,omitempty" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown"`
	//nolint:lll // Swagger enum list
	ManualOSFamily *string `json:"manual_os_family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
}

// CreateDeviceInput holds the fields accepted by POST /api/v1/devices.
type CreateDeviceInput struct {
	Name  string  `json:"name"`
	Notes *string `json:"notes,omitempty"`
}

// UpdateDeviceInput holds the fields accepted by PUT /api/v1/devices/{id}.
// Each supplied type or OS replaces its details. Use "unset" to clear that group.
// Omit tags to preserve them or send an empty list to clear them.
type UpdateDeviceInput struct {
	Name  *string   `json:"name,omitempty"`
	Notes *string   `json:"notes,omitempty"`
	Tags  *[]string `json:"tags,omitempty" maxItems:"100"`
	//nolint:lll // Swagger enum list
	ManualDeviceType       *string `json:"manual_device_type,omitempty" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown,unset"`
	ManualDeviceTypeReason *string `json:"manual_device_type_reason,omitempty" maxLength:"500"`
	//nolint:lll // Swagger enum list
	ManualOSFamily  *string `json:"manual_os_family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other,unset"`
	ManualOSName    *string `json:"manual_os_name,omitempty" maxLength:"100"`
	ManualOSVersion *string `json:"manual_os_version,omitempty" maxLength:"100"`
	ManualOSReason  *string `json:"manual_os_reason,omitempty" maxLength:"500"`
}

// DeviceSignals bundles a device with its known MACs and names for bulk matching.
// Used to score candidates without N+1 queries.
type DeviceSignals struct {
	Device     Device
	KnownMACs  []string
	KnownNames []DeviceKnownNameSignal
}

// DeviceKnownNameSignal is the minimal name+source pair used during matching.
type DeviceKnownNameSignal struct {
	Name   string
	Source string
}

// DecisionActor holds only the authenticated identity needed for the audit.
// Never include credentials, token hashes or session identifiers.
type DecisionActor struct {
	Kind        string
	Name        string
	APIKeyID    string
	OIDCIssuer  string
	OIDCSubject string
}
