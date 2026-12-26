//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListHosts_LowConfidenceOfKnownType covers the filters the MCP tool
// list_unidentified_hosts combines: inferred, at or below a confidence, and of
// a type other than unknown, which the classifier stores as inferred too.
func TestListHosts_LowConfidenceOfKnownType(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	hosts := []struct {
		ip, deviceType string
		confidence     int
	}{
		{"198.18.54.1", "unknown", 0},
		{"198.18.54.2", "iot", 30},
		{"198.18.54.3", "router", 80},
	}
	for _, h := range hosts {
		_, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, h.ip)
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (ip_address, device_type, device_type_source, device_type_confidence)
			 VALUES ($1, $2, 'inferred', $3)`, h.ip, h.deviceType, h.confidence)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		for _, h := range hosts {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, h.ip)
		}
	})

	maxConfidence := 50
	listed, total, err := repo.ListHosts(ctx, &HostFilters{
		Search:           "198.18.54.",
		DeviceTypeSource: DeviceTypeSourceInferred,
		MaxConfidence:    &maxConfidence,
		Expr:             &FilterExpr{Field: "device_type", Cmp: "is_not", Value: "unknown"},
	}, 0, 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "198.18.54.2", listed[0].IPAddress.String())
	assert.EqualValues(t, 1, total)
}
