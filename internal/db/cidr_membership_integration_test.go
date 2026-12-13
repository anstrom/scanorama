//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCIDRMembership_IncludesNetworkAddress checks that the SQL objects which
// test host ↔ network membership treat an address equal to the network as a
// member (<<=), so a /32 network contains its single host.
func TestCIDRMembership_IncludesNetworkAddress(t *testing.T) {
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanups below need the connection.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	const (
		hostIP      = "127.10.7.9"
		networkCIDR = "127.10.7.9/32"
	)

	// Clear rows a killed earlier run may have left behind (cidr and ip are unique).
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, hostIP)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `DELETE FROM networks WHERE cidr = $1::cidr`, networkCIDR)
	require.NoError(t, err)

	networkID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
		networkID, "cidr-membership-"+networkID.String()[:8], networkCIDR)
	require.NoError(t, err)

	hostID := uuid.New()
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, networkID)
	})

	// The hosts INSERT fires update_network_host_counts().
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, $3, 'tcp', NOW(), NOW())`,
		hostID, hostIP, HostStatusUp)
	require.NoError(t, err)

	t.Run("trigger counts the host", func(t *testing.T) {
		var total, active int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT host_count, active_host_count FROM networks WHERE id = $1`, networkID,
		).Scan(&total, &active))
		assert.Equal(t, 1, total)
		assert.Equal(t, 1, active)
	})

	t.Run("network_summary counts the host", func(t *testing.T) {
		var total, active int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT total_hosts, active_hosts FROM network_summary WHERE network = $1`, networkCIDR,
		).Scan(&total, &active))
		assert.Equal(t, 1, total)
		assert.Equal(t, 1, active)
	})

	t.Run("is_ip_excluded honours a /32 exclusion", func(t *testing.T) {
		_, err := database.ExecContext(ctx,
			`INSERT INTO network_exclusions (network_id, excluded_cidr) VALUES ($1, $2::cidr)`,
			networkID, networkCIDR)
		require.NoError(t, err)

		var excluded bool
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT is_ip_excluded($1::inet, $2)`, hostIP, networkID,
		).Scan(&excluded))
		assert.True(t, excluded)
	})
}
