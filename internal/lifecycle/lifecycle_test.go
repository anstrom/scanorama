package lifecycle

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBundled(t *testing.T) {
	s := Bundled()
	require.NoError(t, s.validate())
	require.Equal(t, s.checksum(), s.ID)
	require.Equal(t, license, s.Notice)
	for _, tc := range []struct {
		input               Input
		status, cycle, date string
	}{
		{Input{Product: gitlab, Version: "17.8.2"}, Ended, "17.8", "2025-04-17"},
		{Input{Product: "apple-iphone-6"}, Ended, "6", "2023-01-23"},
		{Input{Product: "apple-iphone-13"}, Supported, "13", ""},
		{Input{Product: "apple-iphone-15"}, Supported, "15", ""},
	} {
		got := Evaluate(s, tc.input, s.FetchedAt, 0)
		require.Equal(t, tc.status, got.Status)
		require.Equal(t, tc.cycle, got.Cycle)
		require.Equal(t, tc.date, got.EndOfLife)
		require.Equal(t, s.ID, got.SnapshotID)
	}
}

func TestUncertain(t *testing.T) {
	s := Bundled()
	for _, input := range []Input{
		{Product: gitlab}, {Product: gitlab, Version: "17.8"}, {Product: gitlab, Version: "17.8.2-dev"},
		{Product: gitlab, Version: "17.8.2", Build: "custom"},
		{Product: gitlab, Version: "17.8.2", Edition: "extended"},
		{Product: gitlab, Version: "17.8.2", PackageSource: "distribution"},
		{Product: gitlab, Version: "17.8.2", Ambiguous: true},
		{Product: gitlab, Version: "017.8.2"}, {Product: gitlab, Version: "99.0.1"},
		{Product: "apple-iphone"}, {Product: "unifi-os", Version: "4.1.13"},
	} {
		got := Evaluate(s, input, s.FetchedAt, 0)
		require.Equal(t, Unknown, got.Status, "%+v", input)
		require.NotEmpty(t, got.Reason)
	}
}

func TestDeadlineWithoutRefresh(t *testing.T) {
	start := time.Date(2025, time.April, 16, 23, 59, 59, 0, time.UTC)
	in := Input{Product: gitlab, Version: "17.8.2", Edition: "ee"}
	ended := false
	s := Snapshot{ID: "s", FetchedAt: start, Releases: []Release{{
		Product: gitlab, Cycle: "17.8", EndOfLife: "2025-04-17", IsEOL: &ended,
	}}}
	require.Equal(t, Supported, Evaluate(s, in, start, 0).Status)
	midnight := start.Add(time.Second).In(time.FixedZone("offset", -3600))
	got := Evaluate(s, in, midnight, 0)
	require.Equal(t, Ended, got.Status)
	require.Equal(t, "2025-04-17", got.EvalDate)
	require.Equal(t, got, Evaluate(s, in, midnight, 0))
	require.Equal(t, Unknown, Evaluate(s, in, start.Add(-time.Second), 0).Status)
	stale := Evaluate(s, in, start.Add(time.Hour), time.Hour)
	require.True(t, stale.Stale)
	require.Equal(t, Unknown, stale.Status)
	require.Equal(t, got.EndOfLife, stale.EndOfLife)

	ended = true
	require.Equal(t, "conflicting-schedule", Evaluate(s, in, midnight, 0).Reason)
	s.Releases[0].EndOfLife = ""
	require.Equal(t, Ended, Evaluate(s, in, start, 0).Status)
	require.Equal(t, Unknown, Evaluate(s, in, start.Add(DefaultMaxAge), 0).Status)
}

// A result that an earlier revision assessed can differ, since a conflicting
// release counted as a missing one before revision 3.
func TestMappingRevision(t *testing.T) {
	s := Bundled()
	conflicting := Evaluate(s, Input{Product: gitlab, Ambiguous: true}, s.FetchedAt, 0)
	require.Equal(t, "conflicting-release", conflicting.Reason)
	require.Equal(t, "3", conflicting.MappingRevision)
}
