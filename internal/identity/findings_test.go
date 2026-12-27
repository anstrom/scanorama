package identity

import (
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

func endedRelease() Current {
	c := report("first", "17.8.2", reportTime).Claims[0]
	return Current{Claim: c, State: accepted, Assessment: lifecycle.Result{
		Product: "gitlab", Milestone: "maintenance-support", Cycle: "17.8", Status: lifecycle.Ended,
		EndOfLife: "2025-04-17", SnapshotID: "snapshot-a", CheckedAt: reportTime,
	}}
}

func TestFindingLifecycle(t *testing.T) {
	c := endedRelease()
	now := reportTime
	var findings []Finding
	evaluate := func() Finding {
		now = now.Add(time.Hour)
		findings = Reconcile(findings, []Current{c}, now)
		require.Len(t, findings, 1)
		return findings[0]
	}
	first := evaluate()
	require.Equal(t, "open", first.State)
	require.Len(t, first.Events, 1)
	require.Equal(t, c.ID, first.Events[0].ClaimID)
	c.Assessment.CheckedAt = now
	c.Assessment.SnapshotID = "snapshot-b"
	require.Len(t, evaluate().Events, 1)
	c.ID, c.Version, c.Assessment.Cycle = "next", "17.9.1", "17.9"
	updated := evaluate()
	require.Len(t, updated.Events, 2)
	require.Equal(t, first.ID, updated.ID)
	require.Equal(t, "17.8", updated.Events[0].Assessment.Cycle)

	c.Assessment.Stale = true
	review := evaluate()
	require.Equal(t, "needs-review", review.State)
	require.Len(t, review.Events, 3)
	c.Assessment.Stale = false
	c.Assessment.Status = lifecycle.Supported
	c.Version, c.Assessment.Cycle = "19.3.3", "19.3"
	resolved := evaluate()
	require.Equal(t, "resolved", resolved.State)
	require.Equal(t, "resolved", Reconcile(findings, nil, now)[0].State)
	c = endedRelease()
	reopened := evaluate()
	require.Equal(t, "open", reopened.State)
	require.Equal(t, first.ID, reopened.ID)
	require.Len(t, reopened.Events, 5)
	c.Assessment.Status = lifecycle.Supported
	c.Assessment.EndOfLife = "2027-06-01"
	c.Assessment.SnapshotID = "corrected"
	corrected := evaluate()
	require.Equal(t, "withdrawn", corrected.State)
	require.Equal(t, "schedule-corrected", corrected.Events[5].Reason)
	require.Len(t, first.Events, 1)
}

func TestFindingRequiresCurrentEvidence(t *testing.T) {
	a := endedRelease()
	now := reportTime
	first := Reconcile(nil, []Current{a}, now)
	for _, mutate := range []func(*Current){
		func(c *Current) { c.State = candidate },
		func(c *Current) { c.State = stale },
		func(c *Current) { c.State = disputed },
		func(c *Current) { c.State = closedState },
		func(c *Current) { c.Reason = "version-conflict" },
		func(c *Current) { c.Assessment.Product = "other" },
		func(c *Current) { c.Assessment.Stale = true },
		func(c *Current) { c.Assessment.Status = lifecycle.Unknown },
	} {
		b := a
		mutate(&b)
		require.Empty(t, Reconcile(nil, []Current{b}, now))
		require.Equal(t, "needs-review", Reconcile(first, []Current{b}, now)[0].State)
	}
	require.Equal(t, "needs-review", Reconcile(first, nil, now)[0].State)
	a.State = retracted
	require.Equal(t, "withdrawn", Reconcile(first, []Current{a}, now)[0].State)
}

func TestFindingKeysIncludeRouteAndMilestone(t *testing.T) {
	a := endedRelease()
	b := a
	b.Subject.VirtualHost = "other.example"
	first := Reconcile(nil, []Current{a, b}, reportTime)
	require.Len(t, first, 2)
	require.NotEqual(t, first[0].ID, first[1].ID)
	require.Equal(t, first, Reconcile(first, []Current{b, a}, reportTime))
	a.Assessment.Milestone = "other"
	got := Reconcile(first, []Current{a, b}, reportTime)
	require.Len(t, got, 3)
	require.Equal(t, got, Reconcile(got, []Current{a, b}, reportTime))
}
