// Package identity derives product identities and lifecycle findings from local evidence.
package identity

import (
	"time"
)

type Subject struct {
	Scope       string `json:"scope"`
	HostID      string `json:"host_id"`
	Address     string `json:"address,omitempty"`
	Transport   string `json:"transport,omitempty"`
	Port        int    `json:"port,omitempty"`
	VirtualHost string `json:"virtual_host,omitempty"`
}

type Evidence struct {
	Signal        string `json:"signal"`
	Name          string `json:"name"`
	Version       string `json:"version,omitempty"`
	Edition       string `json:"edition,omitempty"`
	Build         string `json:"build,omitempty"`
	PackageSource string `json:"package_source,omitempty"`
}

type Observation struct {
	ID         string     `json:"id"`
	Subject    Subject    `json:"subject"`
	ObservedAt time.Time  `json:"observed_at"`
	Source     string     `json:"source"`
	State      string     `json:"state,omitempty"`
	Evidence   []Evidence `json:"evidence"`
}

type Claim struct {
	ID            string    `json:"id"`
	ObservationID string    `json:"observation_id"`
	Subject       Subject   `json:"subject"`
	ObservedAt    time.Time `json:"observed_at"`
	Source        string    `json:"source"`
	Product       string    `json:"product"`
	Kind          string    `json:"kind"`
	Component     string    `json:"component,omitempty"`
	Rule          string    `json:"rule,omitempty"`
	EvidenceIndex int       `json:"evidence_index"`
	Version       string    `json:"version,omitempty"`
	Edition       string    `json:"edition,omitempty"`
	Build         string    `json:"build,omitempty"`
	PackageSource string    `json:"package_source,omitempty"`
}

type Policy struct {
	ObservationMaxAge time.Duration
	SnapshotMaxAge    time.Duration
}
