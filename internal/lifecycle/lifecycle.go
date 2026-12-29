// Package lifecycle evaluates identified products against public release
// schedules. Only Fetch contacts the provider. Evaluate is entirely local.
package lifecycle

import (
	"regexp"
	"strings"
	"time"
)

const (
	Unknown       = "unknown"
	Ended         = "ended"
	Supported     = "supported"
	DefaultMaxAge = 7 * 24 * time.Hour
	gitlab        = "gitlab"
	iphone        = "iphone"
	maintenance   = "maintenance-support"
	device        = "device-support"
)

type Input struct {
	Product, Version, Edition, Build, PackageSource string
	// Ambiguous means that equally good sources differ about the release. An empty
	// field is then no proof that there is nothing to say.
	Ambiguous bool
}

type Result struct {
	Product         string    `json:"product"`
	Provider        string    `json:"provider"`
	ProviderProduct string    `json:"provider_product,omitempty"`
	Cycle           string    `json:"cycle,omitempty"`
	Milestone       string    `json:"milestone,omitempty"`
	ProviderLabel   string    `json:"provider_label,omitempty"`
	EndOfLife       string    `json:"end_of_life,omitempty"`
	Status          string    `json:"status"`
	Reason          string    `json:"reason,omitempty"`
	MappingRevision string    `json:"mapping_revision"`
	SnapshotID      string    `json:"snapshot_id,omitempty"`
	FetchedAt       time.Time `json:"fetched_at"`
	CheckedAt       time.Time `json:"checked_at"`
	EvalDate        string    `json:"eval_date"`
	Stale           bool      `json:"stale"`
}

// The provider uses separate active and maintenance cutoffs for GitLab.
// Only eolFrom corresponds to the milestones here.
var labels = map[string]string{gitlab: "Maintenance Support", iphone: "Supported"}

var gitlabVersion = regexp.MustCompile(`^((?:0|[1-9]\d*)\.(?:0|[1-9]\d*))\.(?:0|[1-9]\d*)$`)

// Keep the reviewed mappings explicit. Any new resolver or change to
// eligibility must increment MappingRevision in Evaluate.
func (r *Result) resolve(in Input) string {
	switch in.Product {
	case gitlab:
		r.ProviderProduct, r.Milestone = gitlab, maintenance
		if in.Ambiguous {
			return "conflicting-release"
		}
		switch strings.ToLower(in.PackageSource) {
		case "", "upstream", gitlab:
		default:
			return "unverified-package-source"
		}
		switch strings.ToLower(in.Edition) {
		case "", "ce", "ee", "community", "enterprise":
		default:
			return "unknown-edition"
		}
		if in.Version == "" {
			return "missing-version"
		}
		match := gitlabVersion.FindStringSubmatch(in.Version)
		if match == nil || in.Build != "" {
			return "ambiguous-version"
		}
		r.Cycle = match[1]
	default:
		mapping, ok := hardware[in.Product]
		if !ok {
			return "unmapped-product"
		}
		r.ProviderProduct, r.Milestone, r.Cycle = mapping.product, device, mapping.cycle
	}
	return ""
}

// Mapping describes coverage without assessing an installation or a release.
// A cycle can be absent when it depends on a version, as for GitLab.
type Mapping struct {
	Mapped          bool   `json:"mapped" validate:"required"`
	ProviderProduct string `json:"provider_product,omitempty"`
	Milestone       string `json:"milestone,omitempty"`
	Cycle           string `json:"cycle,omitempty"`
}

// ProductMapping returns the reviewed mapping for a catalog ID.
func ProductMapping(id string) Mapping {
	var r Result
	r.resolve(Input{Product: id})
	return Mapping{Mapped: r.ProviderProduct != "", ProviderProduct: r.ProviderProduct,
		Milestone: r.Milestone, Cycle: r.Cycle}
}

// Evaluate applies a snapshot returned by Bundled, Fetch or Decode. A stale
// schedule retains its deadline for display but cannot authorize a finding.
func Evaluate(s Snapshot, in Input, now time.Time, maxAge time.Duration) Result {
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	r := Result{
		Product: in.Product, Provider: "endoflife.date", SnapshotID: s.ID, FetchedAt: s.FetchedAt,
		MappingRevision: "3", CheckedAt: now.UTC(), EvalDate: now.UTC().Format(time.DateOnly),
		Status: Unknown, Stale: s.FetchedAt.IsZero() || !now.Before(s.FetchedAt.Add(maxAge)),
	}
	r.Reason = r.resolve(in)
	r.ProviderLabel = labels[r.ProviderProduct]
	if r.Reason != "" {
		return r
	}
	if s.ID == "" || s.FetchedAt.IsZero() || s.FetchedAt.After(now) {
		r.Reason = "invalid-snapshot"
		return r
	}
	for _, release := range s.Releases {
		if release.Product == r.ProviderProduct && release.Cycle == r.Cycle {
			r.apply(release)
			return r
		}
	}
	r.Reason = "missing-cycle"
	return r
}

func (r *Result) apply(release Release) {
	r.EndOfLife = release.EndOfLife
	asOf := r.FetchedAt.UTC().Format(time.DateOnly)
	switch {
	case r.Stale:
		r.Reason = "stale-snapshot"
	case r.EndOfLife != "" && release.IsEOL != nil && *release.IsEOL != (r.EndOfLife <= asOf):
		r.Reason = "conflicting-schedule"
	case r.EndOfLife != "" && r.EndOfLife <= r.EvalDate:
		r.Status = Ended
	case release.IsEOL == nil:
		r.Reason = "missing-status"
	case *release.IsEOL:
		r.Status = Ended
	default:
		r.Status = Supported
	}
}
