//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hold the lower UUID until discovery is waiting for it. An incumbent-first
// swap already holds the higher UUID at this point and deadlocks the writer.
func TestDiscoveryDHCP_SwapLockOrder(t *testing.T) {
	database := connectTestDB(t)
	discovery := NewDiscoveryRepository(database)
	hosts := NewHostRepository(database)
	low := uuid.MustParse("00000000-0000-4000-8000-000000002009")
	high := uuid.MustParse("ffffffff-ffff-4fff-bfff-ffffffff2009")
	const (
		target = "192.0.2.211"
		oldIP  = "192.0.2.212"
		mac    = "00:11:22:33:20:09"
	)

	for _, tc := range []struct {
		name             string
		incumbent, mover uuid.UUID
		change           string
		want             SightingOutcome
	}{
		{"lower mover", high, low, "", SightingOutcome{VacatedHostID: high, MovedFromIP: oldIP}},
		{"lower incumbent", low, high, "", SightingOutcome{VacatedHostID: low, MovedFromIP: oldIP}},
		{"mover became a router", high, low, "UPDATE hosts SET device_type = 'router' WHERE id = $1",
			SightingOutcome{RecordedConflict: true}},
		{"incumbent moved away", low, high,
			"UPDATE hosts SET ip_address = '192.0.2.213' WHERE id = $1", SightingOutcome{MovedFromIP: oldIP}},
		{"incumbent learned the MAC", low, high,
			"INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, '00:11:22:33:20:09')",
			SightingOutcome{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, err := database.ExecContext(ctx, `
				INSERT INTO hosts (id, ip_address, mac_address, status)
				VALUES ($1, $2, '00:11:22:33:20:08', 'up'), ($3, $4, $5, 'up')`,
				tc.incumbent, target, tc.mover, oldIP, mac)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := database.ExecContext(context.Background(),
					"DELETE FROM hosts WHERE id IN ($1, $2)", low, high)
				assert.NoError(t, err)
			})

			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			const lock = "SELECT id FROM hosts WHERE id = $1 FOR UPDATE"
			_, err = tx.ExecContext(ctx, lock, low)
			require.NoError(t, err)

			type result struct {
				outcome SightingOutcome
				err     error
			}
			done := make(chan result, 1)
			go func() {
				out, err := discovery.RecordDiscoveredHost(ctx, &DiscoveredHost{
					IPAddress: target, MACAddress: mac, Method: DiscoveryMethodARP, Status: HostStatusUp,
				}, "192.0.2.0/24", nil, true)
				done <- result{out, err}
			}()
			// Poll from the writer itself so the test needs just two connections.
			require.Eventually(t, func() bool {
				var blocked bool
				err := tx.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
				)`).Scan(&blocked)
				return err == nil && blocked
			}, 10*time.Second, 10*time.Millisecond, "discovery never waited for the lower ID")
			_, err = tx.ExecContext(ctx, lock, high)
			require.NoError(t, err, "writer must be able to lock the higher ID")
			if tc.change != "" {
				_, err = tx.ExecContext(ctx, tc.change, low)
				require.NoError(t, err)
			}
			require.NoError(t, tx.Commit())
			got := <-done
			require.NoError(t, got.err)
			assert.Equal(t, tc.want, got.outcome)
			incumbent, err := hosts.GetHost(ctx, tc.incumbent)
			require.NoError(t, err)
			assert.Equal(t, tc.want.VacatedHostID == tc.incumbent, incumbent.IPVacated)
			mover, err := hosts.GetHost(ctx, tc.mover)
			require.NoError(t, err)
			if tc.want.MovedFromIP != "" {
				assert.Equal(t, target, mover.IPAddress.String())
			} else {
				assert.Equal(t, oldIP, mover.IPAddress.String())
			}
		})
	}
}
