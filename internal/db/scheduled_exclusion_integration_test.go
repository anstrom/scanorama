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

func TestHostScheduledExclusion(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "192.0.2.216"
	id := uuid.New()
	err := repo.CreateOrUpdate(ctx, &Host{ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}, Status: HostStatusUp})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id) })

	for _, excluded := range []bool{true, false} {
		host, err := repo.UpdateHost(ctx, id, UpdateHostInput{ExcludeScheduledScans: &excluded})
		require.NoError(t, err)
		assert.Equal(t, excluded, host.ExcludeScheduledScans)
		assert.False(t, host.IgnoreScanning)

		scheduled, err := NewSchedulerRepository(database).HostsForScheduledScan(ctx, ScheduledScanFilter{
			Networks: []string{ip + "/32"}, LiveHostsOnly: true,
		})
		require.NoError(t, err)
		if excluded {
			assert.Empty(t, scheduled)
		} else {
			require.Len(t, scheduled, 1)
			assert.Equal(t, id, scheduled[0].ID)
		}
		for _, batch := range []bool{true, false} {
			rows, total, err := repo.ListHosts(ctx, &HostFilters{Network: ip, ScheduledScan: batch}, 0, 1)
			require.NoError(t, err)
			if excluded && batch {
				assert.Empty(t, rows)
				assert.Zero(t, total)
			} else {
				require.Len(t, rows, 1)
				assert.Equal(t, int64(1), total)
				assert.Equal(t, excluded, rows[0].ExcludeScheduledScans)
			}
		}
	}
}

// A retired record can still have status "up". It must never override
// the current occupant's exclusions, even in a schedule without filters.
func TestScheduledExclusionsAfterAddressReuse(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	seedRetiredHost(ctx, t, database)
	repo := NewSchedulerRepository(database)
	filters := []ScheduledScanFilter{
		{},
		{LiveHostsOnly: true, Networks: []string{currentAddrNetwork}},
	}
	for _, filter := range filters {
		rows, err := repo.HostsForScheduledScan(ctx, filter)
		require.NoError(t, err)
		assert.Empty(t, rows, "retired address without a successor")
	}

	// Simulate address reuse only in the disposable database.
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	current := inventoryExec(t, database, `INSERT INTO hosts(ip_address, status)
		VALUES ($1, 'up') RETURNING id`, currentAddrIP)

	for _, tc := range []struct {
		name            string
		ignore, exclude bool
	}{
		{"excluded from schedules", false, true},
		{"ignored", true, false},
		{"current owner only", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, `UPDATE hosts SET ignore_scanning=$2,
				exclude_scheduled_scans=$3 WHERE id=$1`, current, tc.ignore, tc.exclude)
			require.NoError(t, err)
			for _, filter := range filters {
				rows, err := repo.HostsForScheduledScan(ctx, filter)
				require.NoError(t, err)
				if tc.ignore || tc.exclude {
					assert.Empty(t, rows)
					continue
				}
				require.Len(t, rows, 1)
				assert.Equal(t, current, rows[0].ID)
			}
		})
	}
}
