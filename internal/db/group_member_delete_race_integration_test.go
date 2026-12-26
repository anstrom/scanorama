//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// A host deleted while a member change is being made is reported as not found:
// the change waits for the delete instead of answering from before it.
func TestGroupMemberChange_HostDeletedMeanwhile(t *testing.T) {
	connectTestDB(t) // migrates, or skips
	// Three sessions are busy at once: the delete, the change and the poll.
	cfg := testDBConfig()
	cfg.MaxOpenConns = 4
	database, err := Connect(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	groups := NewGroupRepository(database)
	hosts := NewHostRepository(database)

	for name, change := range map[string]func(context.Context, uuid.UUID, []uuid.UUID) (int64, error){
		"add":    groups.AddHostsToGroup,
		"remove": groups.RemoveHostsFromGroup,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			const ip = "192.0.2.186" // documentation range
			_, err := database.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", ip)
			require.NoError(t, err)
			host, err := hosts.CreateHost(ctx, CreateHostInput{IPAddress: ip, Status: HostStatusUp})
			require.NoError(t, err)
			group, err := groups.CreateGroup(ctx, CreateGroupInput{Name: "delete-race-" + uuid.NewString()})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, groups.DeleteGroup(context.Background(), group.ID)) })
			if name == "remove" {
				requireRows(t, 1)(groups.AddHostsToGroup(ctx, group.ID, []uuid.UUID{host.ID}))
			}

			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			var deleter int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&deleter))
			_, err = tx.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", host.ID)
			require.NoError(t, err)

			result := make(chan error, 1)
			go func() {
				_, err := change(ctx, group.ID, []uuid.UUID{host.ID})
				result <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				err := database.QueryRowContext(ctx,
					"SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))",
					deleter).Scan(&blocked)
				return err == nil && blocked
			}, 10*time.Second, 10*time.Millisecond, "the change never waited for the delete")
			require.NoError(t, tx.Commit())

			err = <-result
			require.True(t, errors.IsNotFound(err), "expected not-found error, got: %v", err)
			assert.Contains(t, err.Error(), "host with ID "+host.ID.String()+" not found")
		})
	}
}

// A member change locks its hosts in ID order, as a host merge does, so the two
// cannot deadlock. The host with the higher ID is stored first, so that a scan
// in table order would lock it first.
func TestGroupMemberChange_LocksHostsInMergeOrder(t *testing.T) {
	connectTestDB(t) // migrates, or skips
	// Three sessions are busy at once: the merge, the change and the poll.
	cfg := testDBConfig()
	cfg.MaxOpenConns = 4
	database, err := Connect(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	groups := NewGroupRepository(database)

	low := uuid.MustParse("00000000-0000-4000-8000-0000000000a1")
	high := uuid.MustParse("ffffffff-ffff-4fff-bfff-ffffffffffa2")
	for name, change := range map[string]func(context.Context, uuid.UUID, []uuid.UUID) (int64, error){
		"add":    groups.AddHostsToGroup,
		"remove": groups.RemoveHostsFromGroup,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			removeHosts := func() {
				_, err := database.ExecContext(context.Background(),
					"DELETE FROM hosts WHERE id IN ($1, $2)", low, high)
				assert.NoError(t, err)
			}
			removeHosts()
			t.Cleanup(removeHosts)
			for _, host := range []struct {
				id uuid.UUID
				ip string
			}{{high, "192.0.2.187"}, {low, "192.0.2.188"}} {
				_, err := database.ExecContext(ctx,
					"INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')", host.id, host.ip)
				require.NoError(t, err)
			}
			group, err := groups.CreateGroup(ctx, CreateGroupInput{Name: "lock-order-" + uuid.NewString()})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, groups.DeleteGroup(context.Background(), group.ID)) })

			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			var merger int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&merger))
			const lock = "SELECT id FROM hosts WHERE id = $1 FOR UPDATE"
			_, err = tx.ExecContext(ctx, lock, low)
			require.NoError(t, err)

			result := make(chan error, 1)
			go func() {
				_, err := change(ctx, group.ID, []uuid.UUID{low, high})
				result <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				err := database.QueryRowContext(ctx,
					"SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))",
					merger).Scan(&blocked)
				return err == nil && blocked
			}, 10*time.Second, 10*time.Millisecond, "the change never waited for the merge")

			_, err = tx.ExecContext(ctx, lock, high)
			require.NoError(t, err, "the merge's second lock")
			require.NoError(t, tx.Commit())
			require.NoError(t, <-result)
		})
	}
}
