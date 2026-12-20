//go:build integration

package db

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	discoveryReceiptsMigration = "072_discovery_inventory_receipts.sql"
	receiptSQL                 = `INSERT INTO discovery_inventory_receipts
		(run_id,observed_ip,host_id,outcome,report_digest)
		VALUES ($1,$2,$3,'created',decode(repeat('ab',32),'hex'))`
)

func TestDiscoveryInventoryReceiptsMigration(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, discoveryReceiptsMigration)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	run := insertReceiptRun(t, database)
	owner := inventoryExec(t, database, insertCandidateOwner, currentAddrIP)
	const observation = `INSERT INTO host_observations (host_id,observed_ip,observation_kind,run_id,
		observer_kind,observer_id,observer_name,observed_at,created_host)
		VALUES ($1,$2,'discovery',$3,'server',gen_random_uuid(),'Local',now(),true)`
	exec(observation, owner, currentAddrIP, run)
	before := hostHistorySnapshot(ctx, t, database, owner)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, discoveryReceiptsMigration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM discovery_inventory_receipts"))
	assert.Zero(t, count, "the original report cannot be reconstructed from inventory")
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, owner))

	current := insertReceiptRun(t, database)
	exec(receiptSQL, current, currentAddrIP, owner)
	script, err := migrationFiles.ReadFile(discoveryReceiptsMigration)
	require.NoError(t, err)
	exec(string(script))
	exec("UPDATE hosts SET retired_at=now() WHERE id=$1", owner)
	successor := inventoryExec(t, database, insertCandidateOwner, currentAddrIP)
	exec("DELETE FROM hosts WHERE id=$1", owner)
	var original uuid.UUID
	require.NoError(t, database.GetContext(ctx, &original, `SELECT host_id FROM discovery_inventory_receipts
		WHERE run_id=$1 AND observed_ip=$2 AND outcome='created' AND candidate_id IS NULL
		AND report_digest=decode(repeat('ab',32),'hex') AND isfinite(recorded_at)`, current, currentAddrIP))
	assert.Equal(t, owner, original)
	_, err = database.ExecContext(ctx, receiptSQL, current, currentAddrIP, successor)
	requireCandidateError(t, err, pqerror.UniqueViolation, "a retry cannot switch owners")
	_, err = database.ExecContext(ctx, receiptSQL, current, "192.0.2.85", owner)
	requireCandidateError(t, err, pqerror.UniqueViolation, "one result per host in a run")

	// A different run may record the new occupant. Job retention only
	// removes its own retry keys and leaves observation history intact.
	next := insertReceiptRun(t, database)
	exec(receiptSQL, next, currentAddrIP, successor)
	exec(receiptSQL, next, "192.0.2.85", uuid.New())
	exec(observation, successor, currentAddrIP, next)
	before = hostHistorySnapshot(ctx, t, database, successor)
	exec("DELETE FROM discovery_jobs WHERE id=$1", next)
	var remaining []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &remaining, "SELECT run_id FROM discovery_inventory_receipts"))
	assert.Equal(t, []uuid.UUID{current}, remaining)
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, successor))
}

func TestDiscoveryInventoryReceiptConcurrentInsert(t *testing.T) {
	t.Run("first writer commits", func(t *testing.T) { raceInventoryReceipt(t, true) })
	t.Run("first writer rolls back", func(t *testing.T) { raceInventoryReceipt(t, false) })
}

func raceInventoryReceipt(t *testing.T, commit bool) {
	t.Helper()
	database, _ := newDiscoveryScratchDB(t.Context(), t, "")
	run := insertReceiptRun(t, database)
	ctx, cancel := context.WithTimeout(t.Context(), recountRaceTimeout)
	defer cancel()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	var worker sync.WaitGroup
	defer func() {
		cancel()
		_ = tx.Rollback()
		worker.Wait()
	}()
	var pid int
	require.NoError(t, tx.GetContext(ctx, &pid, "SELECT pg_backend_pid()"))
	first, second := uuid.New(), uuid.New()
	_, err = tx.ExecContext(ctx, receiptSQL, run, currentAddrIP, first)
	require.NoError(t, err)

	// Session B names the same IP with a different host ID. It must wait
	// for A to finish before PostgreSQL can resolve the unique key.
	result := make(chan error, 1)
	worker.Go(func() {
		_, e := database.ExecContext(ctx, receiptSQL, run, currentAddrIP+"/32", second)
		result <- e
	})
	require.Eventually(t, func() bool {
		var blocked bool
		return database.GetContext(ctx, &blocked, recountRaceWaitingQuery, pid) == nil && blocked
	}, recountRaceWait, recountRacePoll)
	winner := first
	if commit {
		require.NoError(t, tx.Commit())
		requireCandidateError(t, <-result, pqerror.UniqueViolation, "concurrent result")
	} else {
		require.NoError(t, tx.Rollback())
		require.NoError(t, <-result)
		winner = second
	}
	var winners []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &winners, "SELECT host_id FROM discovery_inventory_receipts"))
	require.Equal(t, []uuid.UUID{winner}, winners)
}
