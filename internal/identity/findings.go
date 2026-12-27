package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
)

const (
	findingOpen   = "open"
	needsReview   = "needs-review"
	resolvedState = "resolved"
	withdrawn     = "withdrawn"
)

// Finding tracks a single scoped support policy across release upgrades.
// The release and provider snapshot belong to events, never to the key.
type Finding struct {
	ID        string         `json:"id"`
	Subject   Subject        `json:"subject"`
	Component string         `json:"component,omitempty"`
	Product   string         `json:"product"`
	Milestone string         `json:"milestone"`
	State     string         `json:"state"`
	CheckedAt time.Time      `json:"checked_at"`
	Events    []FindingEvent `json:"events"`
}

type FindingEvent struct {
	At          time.Time        `json:"at"`
	State       string           `json:"state"`
	Reason      string           `json:"reason"`
	ClaimID     string           `json:"claim_id,omitempty"`
	DecisionIDs []string         `json:"decision_ids,omitempty"`
	Version     string           `json:"version,omitempty"`
	Assessment  lifecycle.Result `json:"assessment"`
}

type findingKey struct {
	Subject            Subject
	Component, Product string
}

func (key findingKey) newFinding(milestone string) Finding {
	// JSON framing keeps unrelated, punctuation-containing subjects distinct.
	b, _ := json.Marshal(struct {
		findingKey
		Milestone string
	}{key, milestone})
	digest := sha256.Sum256(b)
	return Finding{
		ID: hex.EncodeToString(digest[:]), Subject: key.Subject, Component: key.Component,
		Product: key.Product, Milestone: milestone,
	}
}

// Reconcile consumes one complete current projection. Losing visibility of
// a previously affected product can never indicate successful remediation.
func Reconcile(previous []Finding, current []Current, now time.Time) []Finding {
	reports := make(map[findingKey]*Current, len(current))
	for i := range current {
		c := &current[i]
		reports[findingKey{subjectKey(c.Subject), c.Component, c.Product}] = c
	}
	results := make([]Finding, 0, len(previous)+len(current))
	for i := range previous {
		f := previous[i]
		f.Events = slices.Clone(f.Events)
		key := findingKey{f.Subject, f.Component, f.Product}
		c := reports[key]
		if c != nil && c.Assessment.Milestone != "" && f.Milestone != c.Assessment.Milestone {
			c = nil
		} else {
			delete(reports, key)
		}
		f.update(c, now)
		results = append(results, f)
	}
	for k, c := range reports {
		if !applicable(c) || c.Assessment.Status != lifecycle.Ended || c.Assessment.Milestone == "" {
			continue
		}
		f := k.newFinding(c.Assessment.Milestone)
		f.update(c, now)
		results = append(results, f)
	}
	slices.SortFunc(results, func(a, b Finding) int { return strings.Compare(a.ID, b.ID) })
	return results
}

func applicable(c *Current) bool {
	return c.State == accepted && c.Reason == "" && !c.Assessment.Stale &&
		(c.Assessment.Product == "" || c.Assessment.Product == c.Product)
}

func (f *Finding) transition(c *Current) (state, reason string) {
	switch {
	case c == nil:
		return needsReview, "missing-evidence"
	case c.State == retracted || c.State == reject:
		return withdrawn, "identification-" + c.State
	case !applicable(c):
		if c.Reason != "" {
			return needsReview, c.Reason
		}
		if c.Assessment.Stale {
			return needsReview, "stale-snapshot"
		}
		return needsReview, "observation-" + c.State
	case c.Assessment.Status == lifecycle.Ended:
		return findingOpen, "support-ended"
	case c.Assessment.Status == lifecycle.Supported:
		for i := len(f.Events) - 1; i >= 0; i-- {
			e := &f.Events[i]
			if e.State != findingOpen {
				continue
			}
			if e.Assessment.Cycle == c.Assessment.Cycle || e.Version == c.Version {
				return withdrawn, "schedule-corrected"
			}
			break
		}
		return resolvedState, "supported-release"
	default:
		return needsReview, "unknown-support"
	}
}

func (f *Finding) update(c *Current, now time.Time) {
	f.CheckedAt = now.UTC()
	state, reason := f.transition(c)
	if (f.State == resolvedState || f.State == withdrawn) && state != findingOpen {
		return
	}
	event := FindingEvent{At: f.CheckedAt, State: state, Reason: reason}
	if c != nil {
		event.ClaimID, event.Version = c.ID, c.Version
		event.DecisionIDs = slices.Clone(c.DecisionIDs)
		event.Assessment = c.Assessment
	}
	// A daily refresh or repeated scan with identical facts isn't an event.
	if len(f.Events) > 0 && f.State == state {
		last := &f.Events[len(f.Events)-1]
		if last.Reason == reason && last.Version == event.Version && last.Assessment.Cycle == event.Assessment.Cycle &&
			last.Assessment.EndOfLife == event.Assessment.EndOfLife {
			return
		}
	}
	f.State = state
	f.Events = append(f.Events, event)
}
