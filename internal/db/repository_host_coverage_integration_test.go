//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHostCoverage_CountsMatchTheirFilters checks that each count is the
// number of hosts its filter lists, across more hosts than a page holds.
func TestHostCoverage_CountsMatchTheirFilters(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	deleteHosts := func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address <<= '198.18.56.0/24'`)
	}
	deleteHosts()
	t.Cleanup(deleteHosts)
	rows := []struct {
		ip, os, deviceType, mac any
	}{
		{"198.18.56.1", nil, nil, nil},
		{"198.18.56.2", "", "unknown", nil},
		{"198.18.56.3", "Linux", "server", "02:00:00:00:56:03"},
		{"198.18.56.4", "Linux", nil, "02:00:00:00:56:04"},
		{"198.18.56.5", "Linux", "nas", nil},
		{"198.18.56.6", nil, "nas", "02:00:00:00:56:06"},
		{"198.18.56.7", "Linux", "nas", "02:00:00:00:56:07"},
	}
	ids := make([]uuid.UUID, len(rows))
	for i, h := range rows {
		require.NoError(t, database.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, os_family, device_type, mac_address)
			VALUES ($1, $2, $3, $4) RETURNING id`,
			h.ip, h.os, h.deviceType, h.mac).Scan(&ids[i]))
	}

	filters := func(expr *FilterExpr) *HostFilters { return &HostFilters{Network: "198.18.56.0/24", Expr: expr} }
	c, err := repo.HostCoverage(ctx, filters(nil))
	require.NoError(t, err)
	assert.Equal(t, len(rows), c.Total)

	var bands [4]int
	for _, id := range ids {
		bands[min(liveHostScore(t, ctx, repo, id)/25, len(bands)-1)]++
	}

	for _, tt := range []struct {
		name        string
		expr        FilterExpr
		count, want int
	}{
		{"os", FilterExpr{Field: "missing", Cmp: "is", Value: "os"}, c.MissingOS, 0},
		{"device type", FilterExpr{Field: "missing", Cmp: "is", Value: "device_type"}, c.MissingDeviceType, 3},
		{"mac", FilterExpr{Field: "missing", Cmp: "is", Value: "mac"}, c.MissingMAC, 3},
		{"has mac", FilterExpr{Field: "missing", Cmp: "is_not", Value: "mac"}, c.Total - c.MissingMAC, 4},
		{"0-24", FilterExpr{Field: "knowledge_score", Cmp: "lt", Value: "25"}, c.Score.Band0to25, bands[0]},
		{"25-49", FilterExpr{Field: "knowledge_score", Cmp: "between", Value: "25", Value2: "49"},
			c.Score.Band25to50, bands[1]},
		{"50-74", FilterExpr{Field: "knowledge_score", Cmp: "between", Value: "50", Value2: "74"},
			c.Score.Band50to75, bands[2]},
		{"75-100", FilterExpr{Field: "knowledge_score", Cmp: "gt", Value: "74"}, c.Score.Band75to100, bands[3]},
		{"beyond smallint", FilterExpr{Field: "knowledge_score", Cmp: "gt", Value: "99999"}, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.count)
			hosts, total, err := repo.ListHosts(ctx, filters(&tt.expr), 0, 1)
			require.NoError(t, err)
			assert.EqualValues(t, tt.want, total)
			assert.LessOrEqual(t, len(hosts), 1)
			filtered, err := repo.HostCoverage(ctx, filters(&tt.expr))
			require.NoError(t, err)
			assert.Equal(t, tt.want, filtered.Total)
		})
	}

	name := FilterExpr{Field: "missing", Cmp: "is", Value: "name"}
	hasName := FilterExpr{Field: "missing", Cmp: "is_not", Value: "name"}
	for want, expr := range map[int]*FilterExpr{
		0: &hasName, 2: name.WithNameless(ids[:2]), len(rows) - 2: hasName.WithNameless(ids[:2]),
	} {
		got, err := repo.ListHostIDs(ctx, filters(expr), 0)
		require.NoError(t, err)
		assert.Len(t, got, want)
	}
}
