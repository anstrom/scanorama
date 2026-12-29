// Package identity derives product identities and lifecycle findings from local evidence.
package identity

import (
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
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
	Automatic     string    `json:"automatic"`
}

type Record struct {
	// PortCurrent is known for an open report with an ownership period.
	// A closure of another period cannot end it, even at the same time.
	PortCurrent *bool       `json:"-"`
	Observation Observation `json:"observation"`
	Revision    string      `json:"revision"`
	Claims      []Claim     `json:"claims"`
}

type Decision struct {
	ID               string    `json:"id"`
	BasisObservation string    `json:"basis_observation"`
	Component        string    `json:"component,omitempty"`
	Product          string    `json:"product"`
	Field            string    `json:"field"`
	Value            string    `json:"value,omitempty"`
	Verdict          string    `json:"verdict"`
	Actor            string    `json:"actor"`
	DecidedAt        time.Time `json:"decided_at"`
	Supersedes       string    `json:"supersedes,omitempty"`
}

type Policy struct {
	ObservationMaxAge time.Duration
	ReportingInterval time.Duration
	SnapshotMaxAge    time.Duration
}

type Current struct {
	Claim
	State       string           `json:"state"`
	Reason      string           `json:"reason,omitempty"`
	DecisionIDs []string         `json:"decision_ids,omitempty"`
	Assessment  lifecycle.Result `json:"assessment"`
}
