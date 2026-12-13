//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHostCountTrigger_RecountsNetworkHostLeft checks that
// update_network_host_counts() recounts the network a host leaves, not only
// the one it is in afterwards: on DELETE (NEW is NULL) and on an ip_address
// change.
func TestHostCountTrigger_RecountsNetworkHostLeft(t *testing.T) {
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanups below need the connection.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	const (
		cidrA = "127.10.8.0/24"
		cidrB = "127.10.9.0/24"
		ipA   = "127.10.8.5"
		ipB   = "127.10.9.5"
	)

	// Clear rows a killed earlier run may have left behind (cidr and ip are unique).
	for _, ip := range []string{ipA, ipB} {
		_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
		require.NoError(t, err)
	}
	for _, cidr := range []string{cidrA, cidrB} {
		_, err := database.ExecContext(ctx, `DELETE FROM networks WHERE cidr = $1::cidr`, cidr)
		require.NoError(t, err)
	}

	insertNetwork := func(cidr string) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
			id, "host-count-"+id.String()[:8], cidr)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, id)
		})
		return id
	}
	netA := insertNetwork(cidrA)
	netB := insertNetwork(cidrB)

	insertHost := func(ip string) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
			 VALUES ($1, $2::inet, $3, 'tcp', NOW(), NOW())`,
			id, ip, HostStatusUp)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
		})
		return id
	}

	counts := func(t *testing.T, networkID uuid.UUID) (total, active int) {
		t.Helper()
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT host_count, active_host_count FROM networks WHERE id = $1`, networkID,
		).Scan(&total, &active))
		return total, active
	}

	t.Run("delete lowers the count", func(t *testing.T) {
		hostID := insertHost(ipA)
		total, active := counts(t, netA)
		require.Equal(t, [2]int{1, 1}, [2]int{total, active}, "precondition: host counted after insert")

		_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, hostID)
		require.NoError(t, err)

		total, active = counts(t, netA)
		assert.Equal(t, 0, total)
		assert.Equal(t, 0, active)
	})

	t.Run("ip change moves the count", func(t *testing.T) {
		hostID := insertHost(ipA)

		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET ip_address = $1::inet WHERE id = $2`, ipB, hostID)
		require.NoError(t, err)

		total, active := counts(t, netA)
		assert.Equal(t, 0, total, "network the host left")
		assert.Equal(t, 0, active, "network the host left")
		total, active = counts(t, netB)
		assert.Equal(t, 1, total, "network the host moved to")
		assert.Equal(t, 1, active, "network the host moved to")
	})
}
