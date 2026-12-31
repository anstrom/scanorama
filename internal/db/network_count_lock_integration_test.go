//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestNetworkHostCounts_WaitForHostInsert(t *testing.T) {
	for _, change := range []string{"create", "change range"} {
		t.Run(change, func(t *testing.T) {
			f, ctx := newMergeRace(t)
			id := uuid.New()
			if change == "change range" {
				f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lock test', '198.51.100.0/24')`, id)
			}
			tx, pid := startLockTestTx(t, f, ctx)
			_, err := tx.ExecContext(ctx, `INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.10', 'up')`)
			require.NoError(t, err)

			done := make(chan error, 1)
			repo := NewNetworkRepository(f.db)
			go func() {
				if change == "create" {
					_, err := repo.InsertNetwork(ctx, "lock test", mergeSubnet, "", "ping", true, true, "")
					done <- err
					return
				}
				_, err := repo.UpdateNetwork(ctx, id, "lock test", mergeSubnet, "", "ping", true, true, nil)
				done <- err
			}()
			// Let the original implementation finish if it never waits. Its
			// stale count is tested below after the host commit.
			require.Eventually(t, func() bool {
				select {
				case err := <-done:
					done <- err
					return true
				default:
				}
				var blocked bool
				err := f.db.GetContext(ctx, &blocked, `SELECT EXISTS (SELECT FROM pg_stat_activity
					WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid)
				return err == nil && blocked
			}, 15*time.Second, 2*time.Millisecond)
			require.NoError(t, tx.Commit())
			require.NoError(t, <-done)
			checkNetworkCounts(t, f.retentionFixture)
		})
	}
}

func TestNetworkHostCounts_MetadataUpdateDoesNotWaitForHost(t *testing.T) {
	f, ctx := newMergeRace(t)
	id := uuid.New()
	f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lock test', $2)`, id, mergeSubnet)
	host := f.record(t, "192.0.2.10", mergeRoleUp)
	tx, _ := startLockTestTx(t, f, ctx)
	_, err := tx.ExecContext(ctx, `SELECT FROM hosts WHERE id = $1 FOR UPDATE`, host)
	require.NoError(t, err)

	updateCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	network, err := NewNetworkRepository(f.db).UpdateNetwork(
		updateCtx, id, "renamed", mergeSubnet, "", "ping", true, false, nil)
	require.NoError(t, err)
	require.Equal(t, "renamed", network.Name)
	require.Equal(t, 1, network.HostCount)
}

func TestNetworkHostCounts_ConflictsOnHostLockTimeout(t *testing.T) {
	f, ctx := newMergeRace(t)
	host := f.record(t, "192.0.2.10", mergeRoleUp)
	tx, _ := startLockTestTx(t, f, ctx)
	_, err := tx.ExecContext(ctx, `SELECT FROM hosts WHERE id = $1 FOR UPDATE`, host)
	require.NoError(t, err)

	insertCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err = NewNetworkRepository(f.db).InsertNetwork(insertCtx, "lock test", mergeSubnet, "", "ping", true, true, "")
	require.True(t, apierrors.IsConflict(err), "expected a retryable conflict, got %v", err)
}

func TestNetworkHostCounts_RechecksCIDRUnderRowLock(t *testing.T) {
	f, ctx := newMergeRace(t)
	id := uuid.New()
	f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lock test', $2)`, id, mergeSubnet)
	tx, pid := startLockTestTx(t, f, ctx)
	_, err := tx.ExecContext(ctx, `UPDATE networks SET cidr = '198.51.100.0/24' WHERE id = $1`, id)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := NewNetworkRepository(f.db).UpdateNetwork(
			ctx, id, "renamed", mergeSubnet, "", "ping", true, false, nil)
		done <- err
	}()
	f.waiting(ctx, t, pid)
	require.NoError(t, tx.Commit())
	require.True(t, apierrors.IsConflict(<-done))
}
