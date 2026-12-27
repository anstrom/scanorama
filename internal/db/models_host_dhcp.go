package db

import (
	"time"

	"github.com/google/uuid"
)

// Conflict resolution actions for POST /hosts/{id}/mac-conflicts/{mac}/resolve.
const (
	MACConflictActionSameHost = "same_host"
	MACConflictActionNewHost  = "new_host"
)

// HostIPHistoryEntry records an IP address observed for a host over time.
type HostIPHistoryEntry struct {
	ID        uuid.UUID `db:"id" json:"id"`
	HostID    uuid.UUID `db:"host_id" json:"host_id"`
	IPAddress string    `db:"ip_address" json:"ip_address"`
	FirstSeen time.Time `db:"first_seen" json:"first_seen"`
	LastSeen  time.Time `db:"last_seen" json:"last_seen"`
	IsCurrent bool      `db:"is_current" json:"is_current"`
}

// HostMACConflict represents an unknown MAC reported at a host's current IP.
type HostMACConflict struct {
	HostID      uuid.UUID `db:"host_id" json:"host_id"`
	ReportedMAC string    `db:"reported_mac" json:"reported_mac"`
	Vendor      *string   `db:"vendor" json:"vendor,omitempty"`
	FirstSeen   time.Time `db:"first_seen" json:"first_seen"`
	LastSeen    time.Time `db:"last_seen" json:"last_seen"`
}

// ResolveMACConflictResult describes the outcome of resolving a MAC conflict.
type ResolveMACConflictResult struct {
	Action    string     `json:"action" enums:"same_host,new_host"`
	HostID    uuid.UUID  `json:"host_id"`
	NewHostID *uuid.UUID `json:"new_host_id,omitempty"`
}

// HostDuplicateSignal names one piece of shared identity evidence between two hosts.
type HostDuplicateSignal struct {
	Kind   string   `json:"kind" enums:"mac,name,ssh_key,certificate"`
	Values []string `json:"values"`
}

// HostDuplicateMatch represents another host that shares strong identity signals.
type HostDuplicateMatch struct {
	HostID    uuid.UUID `json:"host_id"`
	IPAddress string    `json:"ip_address"`
	HostName
	IPVacated bool `json:"ip_vacated,omitempty"`
	// Hostname is the stored hostname, which may not be the display name.
	Hostname   *string               `json:"hostname,omitempty"`
	CustomName *string               `json:"custom_name,omitempty"`
	MACAddress *string               `json:"mac_address,omitempty"`
	Vendor     *string               `json:"vendor,omitempty"`
	Status     string                `json:"status"`
	FirstSeen  time.Time             `json:"first_seen"`
	LastSeen   time.Time             `json:"last_seen"`
	Signals    []HostDuplicateSignal `json:"signals"`
}

// MergeHostResult describes the outcome of merging source into target.
type MergeHostResult struct {
	TargetHostID uuid.UUID `json:"target_host_id"`
	SourceHostID uuid.UUID `json:"source_host_id"`
}
