package identity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMergeFindings(t *testing.T) {
	c := endedRelease()
	source := reconcile(nil, []findingInput{c}, reportTime)
	source = reconcile(source, nil, reportTime.Add(2*time.Hour))
	c.Subject.HostID = "kept"
	target := reconcile(nil, []findingInput{c}, reportTime.Add(time.Hour))
	other := c
	other.Subject.HostID, other.Subject.Address = "server", "192.0.2.2"
	source = append(source, reconcile(nil, []findingInput{other}, reportTime)...)

	got := MergeFindings("kept", target, source)
	require.Len(t, got, 2)
	require.Equal(t, target[0].ID, got[0].ID)
	require.Equal(t, needsReview, got[0].State)
	require.Equal(t, source[0].CheckedAt, got[0].CheckedAt)
	require.Equal(t, []FindingEvent{source[0].Events[0], target[0].Events[0], source[0].Events[1]}, got[0].Events)
	require.Equal(t, "kept", got[1].Subject.HostID)
	require.NotEqual(t, source[1].ID, got[1].ID)
	require.Equal(t, source[1].Events, got[1].Events)
	require.Equal(t, "server", source[1].Subject.HostID)
}

func TestMergeFindingsKeepsOutstandingState(t *testing.T) {
	c := endedRelease()
	open := reconcile(nil, []findingInput{c}, reportTime)
	review := reconcile(open, nil, reportTime.Add(time.Hour))
	c.State = rejectedState
	closed := reconcile(open, []findingInput{c}, reportTime.Add(2*time.Hour))
	for _, active := range [][]Finding{open, review} {
		for _, got := range [][]Finding{
			MergeFindings("kept", closed, active),
			MergeFindings("kept", active, closed),
		} {
			require.Len(t, got, 1)
			require.Equal(t, active[0].State, got[0].State)
			require.Len(t, got[0].Events, len(active[0].Events)+len(closed[0].Events))
			require.Equal(t, withdrawn, got[0].Events[len(got[0].Events)-1].State)
		}
	}
}
