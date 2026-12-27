package identity

import "slices"

// MergeFindings moves both hosts' event histories to the surviving host.
// Findings for the same policy and subject now share one ID. Preserve every
// original event, including its links to claims and decisions.
func MergeFindings(hostID string, target, source []Finding) []Finding {
	merged := make([]Finding, 0, len(target)+len(source))
	index := make(map[string]int)
	for _, group := range [][]Finding{source, target} {
		for i := range group {
			f := group[i]
			f.Subject.HostID = hostID
			key := findingKey{f.Subject, f.Component, f.Product}
			f.ID = key.newFinding(f.Milestone).ID
			at, exists := index[f.ID]
			if !exists {
				index[f.ID] = len(merged)
				merged = append(merged, f)
				continue
			}
			prior := &merged[at]
			prior.Events = slices.Concat(prior.Events, f.Events)
			slices.SortStableFunc(prior.Events, func(a, b FindingEvent) int {
				return a.At.Compare(b.At)
			})
			if n := len(prior.Events); n > 0 {
				prior.State = prior.Events[n-1].State
			}
			if f.CheckedAt.After(prior.CheckedAt) {
				prior.CheckedAt = f.CheckedAt
			}
		}
	}
	return merged
}
