//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestApplicableExclusions checks which stored exclusions apply to a target:
// global ones and those of overlapping networks (all of them for a hostname),
// but never disabled ones or, for an address target, those of unrelated
// networks.
func TestApplicableExclusions(t *testing.T) {
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanups below need the connection.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	const (
		scannedCIDR   = "127.20.0.0/24"
		otherCIDR     = "127.22.0.0/24"
		rangeExcluded = "127.20.0.128/28"
		disabled      = "127.20.0.9/32"
		global        = "127.21.0.5/32"
		otherExcluded = "127.22.0.7/32"
	)

	cleanup := func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM network_exclusions WHERE excluded_cidr = ANY($1::cidr[])`,
			pq.Array([]string{rangeExcluded, disabled, global, otherExcluded}))
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE cidr IN ($1::cidr, $2::cidr)`, scannedCIDR, otherCIDR)
	}
	// Clear rows a killed earlier run may have left behind.
	cleanup()
	t.Cleanup(cleanup)

	insertNetwork := func(cidr string) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
			id, "exclusions-"+id.String()[:8], cidr)
		require.NoError(t, err)
		return id
	}
	insertExclusion := func(networkID *uuid.UUID, cidr string, enabled bool) {
		_, err := database.ExecContext(ctx,
			`INSERT INTO network_exclusions (network_id, excluded_cidr, enabled) VALUES ($1, $2::cidr, $3)`,
			networkID, cidr, enabled)
		require.NoError(t, err)
	}

	scanned := insertNetwork(scannedCIDR)
	other := insertNetwork(otherCIDR)
	insertExclusion(&scanned, rangeExcluded, true)
	insertExclusion(&scanned, disabled, false)
	insertExclusion(nil, global, true)
	insertExclusion(&other, otherExcluded, true)

	repo := NewNetworkRepository(database)

	t.Run("network CIDR target", func(t *testing.T) {
		got, err := repo.ApplicableExclusions(ctx, []string{scannedCIDR})
		require.NoError(t, err)
		cidrs := got.Strings()
		assert.Contains(t, cidrs, rangeExcluded)
		assert.Contains(t, cidrs, global)
		assert.NotContains(t, cidrs, disabled, "a disabled exclusion must be ignored")
		assert.NotContains(t, cidrs, otherExcluded, "another network's exclusion must not apply")
	})

	t.Run("single host target inside the network", func(t *testing.T) {
		got, err := repo.ApplicableExclusions(ctx, []string{"127.20.0.130"})
		require.NoError(t, err)
		assert.Contains(t, got.Strings(), rangeExcluded)
		assert.True(t, got.CoversTarget("127.20.0.130"))
	})

	t.Run("hostname target gets every enabled exclusion", func(t *testing.T) {
		got, err := repo.ApplicableExclusions(ctx, []string{"host.invalid"})
		require.NoError(t, err)
		cidrs := got.Strings()
		assert.Contains(t, cidrs, global)
		assert.Contains(t, cidrs, rangeExcluded)
		assert.Contains(t, cidrs, otherExcluded)
		assert.NotContains(t, cidrs, disabled, "a disabled exclusion must be ignored")
	})
}
