//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	recountRaceTimeout = 30 * time.Second
	recountRaceWait    = 10 * time.Second
	recountRacePoll    = 10 * time.Millisecond
	// One connection each for the host transaction, the waiting update
	// and the lock observer.
	recountRaceConns = 3

	// recountRaceWaitingQuery reports whether another session in this
	// database is waiting on a lock held by the backend $1.
	recountRaceWaitingQuery = `SELECT EXISTS (
		SELECT 1 FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()
		  AND $1 = ANY(pg_blocking_pids(pid)))`
)

func TestNetworkRecountWaitsForHostChange(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	const cidr = "192.0.2.0/24"
	t.Run("edit during retirement", func(t *testing.T) {
		testNetworkRecount(t, cidr, cidr)
	})
	t.Run("create during insert", func(t *testing.T) {
		testNetworkRecount(t, "", cidr)
	})
	t.Run("move during insert", func(t *testing.T) {
		testNetworkRecount(t, "198.51.100.0/24", cidr)
	})
}

func testNetworkRecount(t *testing.T, oldCIDR, cidr string) {
	t.Helper()
	config := testDBConfig()
	config.MaxOpenConns, config.MaxIdleConns = recountRaceConns, recountRaceConns
	database, cleanup, err := setupCleanMigrationDatabase(context.Background(), config, t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	ctx, cancel := context.WithTimeout(t.Context(), recountRaceTimeout)
	defer cancel()
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	repo := NewNetworkRepository(database)

	const name = "recount race"
	var network *Network
	if oldCIDR != "" {
		network, err = repo.InsertNetwork(ctx, name, oldCIDR, "", "tcp", true, true)
		require.NoError(t, err)
	}
	const insert = "INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.10', 'up')"
	change := insert
	want := inventoryCounts{Total: 1, Active: 1}
	if oldCIDR == cidr {
		_, err = database.ExecContext(ctx, insert)
		require.NoError(t, err)
		require.Equal(t, want, inventoryNetworkCounts(t, database, network.ID))
		change = "UPDATE hosts SET retired_at = now() WHERE ip_address = '192.0.2.10'"
		want = inventoryCounts{}
	}

	// Session A changes the inventory and keeps its locks.
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	var blocker int
	require.NoError(t, tx.GetContext(ctx, &blocker, "SELECT pg_backend_pid()"))

	// Session B writes the network. On any failure, cancel B and
	// release A's locks before the scratch database is dropped.
	type updateResult struct {
		network *Network
		err     error
	}
	done := make(chan updateResult, 1)
	var worker sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = tx.Rollback()
		worker.Wait()
	})

	_, err = tx.ExecContext(ctx, change)
	require.NoError(t, err)
	worker.Go(func() {
		var result updateResult
		if network == nil {
			result.network, result.err = repo.InsertNetwork(ctx, name, cidr, "edited", "tcp", true, true)
		} else {
			result.network, result.err = repo.UpdateNetwork(ctx, network.ID, name, cidr, "edited", "tcp", true, true)
		}
		done <- result
	})

	require.Eventually(t, func() bool {
		var waiting bool
		err := database.GetContext(ctx, &waiting, recountRaceWaitingQuery, blocker)
		return err == nil && waiting
	}, recountRaceWait, recountRacePoll, "network write never waited for the host transaction")
	require.NoError(t, tx.Commit())

	var result updateResult
	select {
	case result = <-done:
	case <-time.After(recountRaceWait):
		t.Fatal("network write did not finish after the host transaction committed")
	}
	require.NoError(t, result.err)
	require.NotNil(t, result.network.Description)
	assert.Equal(t, "edited", *result.network.Description)
	assert.Equal(t, want.Total, result.network.HostCount)
	assert.Equal(t, want.Active, result.network.ActiveHostCount)
	assert.Equal(t, want, inventoryNetworkCounts(t, database, result.network.ID))
	assert.Equal(t, inventorySummary{Total: want.Total, Active: want.Active},
		inventoryNetworkSummary(t, database, name))
}
