package scanning

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The stored observation of a host is nmap's time for it only when that lies
// within the run. It is otherwise the start of the run, and never the time the
// result is stored.
func TestAnswerTime(t *testing.T) {
	started := time.Date(2026, 3, 1, 9, 0, 0, 400_000_000, time.UTC)
	now := started.Add(2 * time.Hour)
	second := started.Truncate(time.Second)

	tests := []struct {
		name              string
		nmapDone, started time.Time
		want              time.Time
	}{
		{name: "nmap reports no time", started: started, want: started},
		{name: "nmap reports the epoch", nmapDone: time.Unix(0, 0), started: started, want: started},
		{name: "within the run", nmapDone: second.Add(time.Hour), started: started, want: second.Add(time.Hour)},
		{name: "in the second the run started", nmapDone: second, started: started, want: second},
		{name: "the second before the run", nmapDone: second.Add(-time.Second), started: started, want: started},
		{name: "at the time of storing", nmapDone: now, started: started, want: now},
		{name: "in the future", nmapDone: now.Add(time.Second), started: started, want: started},
		{name: "years ahead", nmapDone: now.AddDate(3, 0, 0), started: started, want: started},
		{name: "no start of the run", nmapDone: second.Add(time.Hour)},
		{name: "neither time"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := answerTime(tc.nmapDone, tc.started, now)
			assert.True(t, got.Equal(tc.want), "got %s, want %s", got, tc.want)
			assert.False(t, got.After(now), "never later than the time of storing")
		})
	}
}

func TestMarkAnswerTimes(t *testing.T) {
	started := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	hosts := []Host{{observedAt: started.Add(time.Minute), startedAt: started.Add(time.Second)}, {}}
	markAnswerTimes(hosts, started, started.Add(time.Hour))
	assert.True(t, hosts[0].answeredAt.Equal(started.Add(time.Minute)))
	assert.True(t, hosts[1].answeredAt.Equal(started))
	assert.True(t, hosts[0].readAt.Equal(started.Add(time.Second)), "scripts read it no earlier")
	assert.True(t, hosts[1].readAt.Equal(started))
}
