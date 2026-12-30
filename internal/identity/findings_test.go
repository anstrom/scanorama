package identity

import (
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

var reportTime = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

func endedRelease() findingInput {
	return findingInput{Subject: Subject{Scope: "lab", HostID: "server", Address: "192.0.2.1",
		Transport: "tcp", Port: 443, VirtualHost: "git.example"}, Component: "software", Product: "gitlab",
		Version: "17.8.2", DecisionIDs: []string{"first"}, State: AnswerAccepted, Assessment: lifecycle.Result{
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
		findings = reconcile(findings, []findingInput{c}, now)
		require.Len(t, findings, 1)
		return findings[0]
	}
	first := evaluate()
	require.Equal(t, "open", first.State)
	require.Len(t, first.Events, 1)
	require.Equal(t, c.DecisionIDs, first.Events[0].DecisionIDs)
	c.Assessment.CheckedAt = now
	c.Assessment.SnapshotID = "snapshot-b"
	require.Len(t, evaluate().Events, 1)
	c.Version, c.Assessment.Cycle = "17.9.1", "17.9"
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
	require.Equal(t, "resolved", reconcile(findings, nil, now)[0].State)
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
	first := reconcile(nil, []findingInput{a}, now)
	for _, mutate := range []func(*findingInput){
		func(c *findingInput) { c.State = AnswerUnidentified },
		func(c *findingInput) { c.Reason = "stale" },
		func(c *findingInput) { c.State = AnswerDisputed },
		func(c *findingInput) { c.State = AnswerUnidentified },
		func(c *findingInput) { c.Reason = "version-conflict" },
		func(c *findingInput) { c.Assessment.Product = "other" },
		func(c *findingInput) { c.Assessment.Stale = true },
		func(c *findingInput) { c.Assessment.Status = lifecycle.Unknown },
	} {
		b := a
		mutate(&b)
		require.Empty(t, reconcile(nil, []findingInput{b}, now))
		require.Equal(t, "needs-review", reconcile(first, []findingInput{b}, now)[0].State)
	}
	require.Equal(t, "needs-review", reconcile(first, nil, now)[0].State)
	a.State = rejectedState
	require.Equal(t, "withdrawn", reconcile(first, []findingInput{a}, now)[0].State)
}

func TestFindingKeysIncludeRouteAndMilestone(t *testing.T) {
	a := endedRelease()
	b := a
	b.Subject.VirtualHost = "other.example"
	first := reconcile(nil, []findingInput{a, b}, reportTime)
	require.Len(t, first, 2)
	require.NotEqual(t, first[0].ID, first[1].ID)
	require.Equal(t, first, reconcile(first, []findingInput{b, a}, reportTime))
	a.Assessment.Milestone = "other"
	got := reconcile(first, []findingInput{a, b}, reportTime)
	require.Len(t, got, 3)
	require.Equal(t, got, reconcile(got, []findingInput{a, b}, reportTime))
}
