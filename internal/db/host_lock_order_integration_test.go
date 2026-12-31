//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergeHosts_BulkHostLockOrder(t *testing.T) {
	for _, name := range []string{"vacated hosts", "remove tags", "discovery misses"} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newMergeRace(t)
			low, high := uuid.MustParse(mergeLowID), uuid.MustParse(mergeHighID)
			// Heap order deliberately differs from UUID order.
			f.exec(`INSERT INTO hosts (id, ip_address, status, ip_vacated, tags) VALUES
				($1, $2, 'up', $5, ARRAY['lab']), ($3, $4, 'up', $5, ARRAY['lab'])`,
				high, mergeIPB, low, mergeIPA, name == "vacated hosts")
			f.exec(`ANALYZE hosts`)
			var run uuid.UUID
			if name == "discovery misses" {
				run = newDiscoveryRun(ctx, t, f.db)
			}
			checkMergeLockOrder(t, f, ctx, low, high, low, false, func() error {
				ids := []uuid.UUID{high, low}
				switch name {
				case "vacated hosts":
					return NewDiscoveryRepository(f.db).MarkVacatedHostsGone(ctx, ids)
				case "remove tags":
					_, err := f.hosts.BulkUpdateTags(ctx, ids, []string{"lab"}, "remove")
					return err
				default:
					_, err := f.hosts.MarkGoneHosts(ctx, mergeSubnet, nil, nil, run, 1)
					return err
				}
			})
			require.Zero(t, f.count(`SELECT count(*) FROM hosts WHERE id = $1`, high))
			switch name {
			case "remove tags":
				assert.Zero(t, f.count(`SELECT cardinality(tags) FROM hosts WHERE id = $1`, low))
			default:
				assert.Equal(t, []string{"gone"}, f.texts(t, `SELECT status FROM hosts WHERE id = $1`, low))
			}
		})
	}
}

func TestMergeHosts_NetworkLockOrder(t *testing.T) {
	for _, name := range []string{"overlapping networks", "discovery move"} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newMergeRace(t)
			low, high := uuid.MustParse(mergeLowID), uuid.MustParse(mergeHighID)
			// The legacy count trigger visits the higher UUID first.
			origin := mergeSubnet
			if name == "discovery move" {
				// The vacate touches only the higher ID. The move touches both.
				origin = "192.0.2.128/25"
			}
			f.exec(`INSERT INTO networks (id, name, cidr) VALUES
				($1, 'destination', '192.0.2.0/25'), ($2, 'origin', $3)`, high, low, origin)
			f.exec(`ANALYZE networks`)
			target := f.record(t, "192.0.2.131", mergeRoleStale)
			source := f.record(t, "192.0.2.31", mergeRoleUp)
			incumbent := f.record(t, "192.0.2.32", "")
			mover := f.record(t, "192.0.2.132", "")
			f.set(incumbent, `mac_address = '00:00:5e:00:53:01'`)
			f.set(mover, `mac_address = '00:00:5e:00:53:02'`)
			checkMergeLockOrder(t, f, ctx, target, source, low, true, func() error {
				if name == "overlapping networks" {
					_, err := f.db.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE id = $1`, incumbent)
					return err
				}
				_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(ctx, &DiscoveredHost{
					IPAddress: "192.0.2.32", MACAddress: "00:00:5e:00:53:02",
					Method: DiscoveryMethodARP, Status: HostStatusUp,
				}, mergeSubnet, nil, true)
				return err
			})
			assert.Zero(t, f.count(`SELECT count(*) FROM hosts WHERE id = $1`, source))
			checkNetworkCounts(t, f.retentionFixture)
			if name == "discovery move" {
				got := f.texts(t, `SELECT host(ip_address) FROM hosts WHERE id = $1`, mover)
				assert.Equal(t, []string{"192.0.2.32"}, got)
			}
		})
	}
}

// Pause the merge holding the first row of the pair. If the writer took the
// second row first, proceeding with the merge creates a real deadlock.
func checkMergeLockOrder(
	t *testing.T, f *mergeFixture, ctx context.Context, target, source, first uuid.UUID,
	holdNetwork bool, write func() error,
) {
	t.Helper()
	tx, err := f.db.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	var pid int
	require.NoError(t, tx.GetContext(ctx, &pid, `SELECT pg_backend_pid()`))
	lock := `SELECT FROM hosts WHERE id = $1 FOR UPDATE`
	if holdNetwork {
		// Take the hosts before pausing at the first network lock.
		lock = `SELECT FROM networks WHERE id = $1 FOR NO KEY UPDATE`
		_, _, err := lockMergePair(ctx, tx, target, source)
		require.NoError(t, err)
	}
	_, err = tx.ExecContext(ctx, lock, first)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- write() }()
	f.waiting(ctx, t, pid)
	mergeErr := mergeHostsTx(ctx, tx, target, source)
	if mergeErr == nil {
		mergeErr = tx.Commit()
	} else {
		rollbackTx(tx)
	}
	writeErr := <-done
	require.NoError(t, mergeErr, "merge")
	require.NoError(t, writeErr, "concurrent writer")
}

func checkNetworkCounts(t *testing.T, f *retentionFixture) {
	t.Helper()
	assert.Zero(t, f.count(`SELECT count(*) FROM networks n
		CROSS JOIN LATERAL (
			SELECT count(*) AS total, count(*) FILTER (WHERE status = 'up') AS active
			FROM hosts WHERE NOT ip_vacated AND ip_address <<= n.cidr
		) counts
		WHERE (n.host_count, n.active_host_count) IS DISTINCT FROM (counts.total, counts.active)`))
}
