//go:build integration

package db

import (
	"context"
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

	t.Run("scheduled scan selection", func(t *testing.T) {
		hosts, err := NewSchedulerRepository(database).HostsForScheduledScan(ctx,
			ScheduledScanFilter{Networks: []string{network}})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{holder}, ids(hosts))
	})
}
