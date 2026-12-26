//go:build integration

package db

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Scans of hosts must not reach an address through the host that lost it.
func TestVacatedHostsAreNotScanTargets_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	const network, ip = "198.51.100.192/28", "198.51.100.200"
	vacated, holder := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{vacated, holder} {
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status, ip_vacated) VALUES ($1, $2::inet, 'up', $3)`,
			id, ip, id == vacated)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id) })
	}
	ids := func(hosts []*Host) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(hosts))
		for _, h := range hosts {
			out = append(out, h.ID)
		}
		return out
	}

	t.Run("ListHosts", func(t *testing.T) {
		repo := NewHostRepository(database)
		all, _, err := repo.ListHosts(ctx, &HostFilters{Network: network}, 0, 10)
		require.NoError(t, err)
		assert.ElementsMatch(t, []uuid.UUID{vacated, holder}, ids(all), "the inventory keeps the host that left")

		held, total, err := repo.ListHosts(ctx, &HostFilters{Network: network, ExcludeVacated: true}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{holder}, ids(held))
		assert.Equal(t, int64(1), total)
	})

	t.Run("batch skips", func(t *testing.T) {
		repo := NewHostRepository(database)
		scope := HostFilters{Status: HostStatusUp, Network: network}
		skips, err := repo.BatchSkips(ctx, scope, 0, nil)
		require.NoError(t, err)
		assert.Equal(t, []BatchSkip{{HostID: vacated, Vacated: true}}, skips)

		scope.ExcludeIDs = []uuid.UUID{vacated}
		rest, total, err := repo.ListHosts(ctx, &scope, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{holder}, ids(rest))
		assert.Equal(t, int64(1), total)
	})

	t.Run("scheduled scan selection", func(t *testing.T) {
		hosts, err := NewSchedulerRepository(database).HostsForScheduledScan(ctx,
			ScheduledScanFilter{Networks: []string{network}})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{holder}, ids(hosts))
	})

	t.Run("HostHoldsAddress", func(t *testing.T) {
		repo := NewSchedulerRepository(database)
		for _, tc := range []struct {
			name string
			id   uuid.UUID
			ip   string
			want bool
		}{
			{"holder", holder, ip, true},
			{"vacated", vacated, ip, false},
			{"moved to another address", holder, "198.51.100.201", false},
			{"deleted", uuid.New(), ip, false},
		} {
			got, err := repo.HostHoldsAddress(ctx, tc.id, IPAddr{IP: net.ParseIP(tc.ip)})
			require.NoError(t, err, tc.name)
			assert.Equal(t, tc.want, got, tc.name)
		}

		_, err := database.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE id = $1`, holder)
		require.NoError(t, err)
		got, err := repo.HostHoldsAddress(ctx, holder, IPAddr{IP: net.ParseIP(ip)})
		require.NoError(t, err)
		assert.False(t, got, "gone")
	})
}
