//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListHosts_DateFilterWholeDay checks that a plain date stands for the full
// UTC day with every operator, and that a timestamp stays exact.
func TestListHosts_DateFilterWholeDay(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	const (
		before  = "198.18.54.1"
		start   = "198.18.54.2"
		midday  = "198.18.54.3"
		nextDay = "198.18.54.4"
	)
	hosts := map[string]string{
		before:  "2026-12-19T23:59:59Z",
		start:   "2026-12-20T00:00:00Z",
		midday:  "2026-12-20T15:00:00Z",
		nextDay: "2026-12-21T00:00:00Z",
	}
	deleteHosts := func() {
		for ip := range hosts {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
		}
	}
	deleteHosts()
	t.Cleanup(deleteHosts)
	for ip, lastSeen := range hosts {
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (ip_address, last_seen) VALUES ($1, $2)`, ip, lastSeen)
		require.NoError(t, err)
	}

	tests := []struct {
		name string
		expr FilterExpr
		want []string
	}{
		{"gt", FilterExpr{Cmp: "gt", Value: "2026-12-20"}, []string{nextDay}},
		{"lt", FilterExpr{Cmp: "lt", Value: "2026-12-20"}, []string{before}},
		{"is", FilterExpr{Cmp: "is", Value: "2026-12-20"}, []string{start, midday}},
		{"is_not", FilterExpr{Cmp: "is_not", Value: "2026-12-20"}, []string{before, nextDay}},
		{"between", FilterExpr{Cmp: "between", Value: "2026-12-20", Value2: "2026-12-20"}, []string{start, midday}},
		{"gt timestamp", FilterExpr{Cmp: "gt", Value: "2026-12-20T00:00:00Z"}, []string{midday, nextDay}},
		{"is timestamp", FilterExpr{Cmp: "is", Value: "2026-12-20T15:00:00Z"}, []string{midday}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.expr.Field = "last_seen"
			listed, _, err := repo.ListHosts(ctx, &HostFilters{Search: "198.18.54.", Expr: &tt.expr}, 0, 10)
			require.NoError(t, err)
			got := make([]string, 0, len(listed))
			for _, h := range listed {
				got = append(got, h.IPAddress.String())
			}
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}
