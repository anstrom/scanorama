package db

import (
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
)

func TestScheduledScanHostQuery(t *testing.T) {
	tests := []struct {
		name         string
		filter       ScheduledScanFilter
		wantContains []string
		wantArgs     []any
	}{
		{
			name:   "no filters",
			filter: ScheduledScanFilter{},
			wantContains: []string{
				"FROM hosts",
				"WHERE ignore_scanning = false AND exclude_scheduled_scans = false AND ip_vacated = false",
			},
			wantArgs: []any{},
		},
		{
			name:         "live hosts only",
			filter:       ScheduledScanFilter{LiveHostsOnly: true},
			wantContains: []string{" AND status = $1"},
			wantArgs:     []any{HostStatusUp},
		},
		{
			name:         "max age",
			filter:       ScheduledScanFilter{MaxAgeHours: 24},
			wantContains: []string{" AND last_seen >= NOW() - INTERVAL '24 hours'"},
			wantArgs:     []any{},
		},
		{
			name:         "os family",
			filter:       ScheduledScanFilter{OSFamily: []string{"linux", "windows"}},
			wantContains: []string{" AND LOWER(current_family) = ANY($1)"},
			wantArgs:     []any{pq.Array([]string{"linux", "windows"})},
		},
		{
			name:         "os family names from before normalization",
			filter:       ScheduledScanFilter{OSFamily: []string{"FreeBSD", "Mac OS X", "embedded"}},
			wantContains: []string{" AND LOWER(current_family) = ANY($1)"},
			wantArgs:     []any{pq.Array([]string{"bsd", "macos", "embedded"})},
		},
		{
			name:         "networks",
			filter:       ScheduledScanFilter{Networks: []string{"192.168.1.0/24", "10.0.0.0/8"}},
			wantContains: []string{" AND (ip_address <<= $1 OR ip_address <<= $2)"},
			wantArgs:     []any{"192.168.1.0/24", "10.0.0.0/8"},
		},
		{
			name: "all filters number their placeholders in order",
			filter: ScheduledScanFilter{
				LiveHostsOnly: true, MaxAgeHours: 6,
				OSFamily: []string{"linux"}, Networks: []string{"10.0.0.0/8", "192.168.1.0/24"},
			},
			wantContains: []string{
				" AND status = $1",
				" AND last_seen >= NOW() - INTERVAL '6 hours'",
				" AND LOWER(current_family) = ANY($2)",
				" AND (ip_address <<= $3 OR ip_address <<= $4)",
			},
			wantArgs: []any{HostStatusUp, pq.Array([]string{"linux"}), "10.0.0.0/8", "192.168.1.0/24"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, args, err := scheduledScanHostQuery(tt.filter, evidenceWindow{}, nil)
			assert.NoError(t, err)

			for _, want := range tt.wantContains {
				assert.Contains(t, query, want)
			}
			assert.Equal(t, tt.wantArgs, args[:len(args)-2])
			assert.Regexp(t, ` ORDER BY last_seen DESC$`, query, "filters must come before ORDER BY")
		})
	}
}

// The network filter uses <<= (contained by or equal). Strict << matches
// nothing for a /32 or /128 network, whose only host equals the network.
func TestScheduledScanHostQuery_NetworkContainsOrEqual(t *testing.T) {
	query, args, err := scheduledScanHostQuery(ScheduledScanFilter{
		LiveHostsOnly: true,
		Networks:      []string{"10.0.0.5/32", "192.168.1.0/24"},
	}, evidenceWindow{}, nil)
	assert.NoError(t, err)

	assert.Contains(t, query, "AND (ip_address <<= $2 OR ip_address <<= $3)")
	assert.NotContains(t, query, "ip_address << $")
	assert.Equal(t, []any{HostStatusUp, "10.0.0.5/32", "192.168.1.0/24"}, args[:len(args)-2])
}
