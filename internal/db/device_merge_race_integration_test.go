//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	mergeRaceTimeout = 30 * time.Second
	mergeRaceWait    = 10 * time.Second
	mergeRacePoll    = 10 * time.Millisecond

	// mergeRaceRejected is the SQLSTATE migration 083 raises for a link to a
	// merged device or a merge into a device that was itself absorbed.
	mergeRaceRejected pqerror.Code = "P1533"
)

// mergeRaceLock takes the row locks a merge holds for its two devices, in
// one fixed order so two opposite merges queue instead of deadlocking.
const mergeRaceLock = `SELECT id FROM devices WHERE id IN ($1, $2) ORDER BY id FOR UPDATE`

// recordMergeRace records source merged into target inside tx, the way a
// merge correction does: lock both devices, write the correction, then the
// device_merges row. It returns the raw driver error.
func recordMergeRace(ctx context.Context, tx *sqlx.Tx, source, target uuid.UUID, basis string) error {
	if _, err := tx.ExecContext(ctx, mergeRaceLock, source, target); err != nil {
		return err
	}
	var correction uuid.UUID
	err := tx.GetContext(ctx, &correction, correctionInsert,
		"merge", source, target, "duplicate", basis, "config_key")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO device_merges(source_device_id, target_device_id, correction_id) VALUES ($1, $2, $3)`,
		source, target, correction)
	return err
}

// mergeRace holds the first session's open merge transaction and the
// second session's pending result.
type mergeRace struct {
	ctx      context.Context
	database *DB
	tx       *sqlx.Tx
	blocker  int
	done     chan error
}

// startMergeRace opens a scratch database, seeds the devices, and records
// source merged into target in a transaction it leaves open.
func startMergeRace(t *testing.T, source, target uuid.UUID, seed func(*DB)) *mergeRace {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), mergeRaceTimeout)
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	for _, id := range []uuid.UUID{source, target} {
		_, err := database.ExecContext(ctx, `INSERT INTO devices (id, name) VALUES ($1, 'Race device')`, id)
		require.NoError(t, err)
	}
	if seed != nil {
		seed(database)
	}

	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	r := &mergeRace{ctx: ctx, database: database, tx: tx, done: make(chan error, 1)}
	require.NoError(t, tx.GetContext(ctx, &r.blocker, "SELECT pg_backend_pid()"))
	require.NoError(t, recordMergeRace(ctx, tx, source, target, "a"))
	// Cleanups run in reverse, so this one cancels the second session and
	// releases the first session's locks before the scratch database drops.
	t.Cleanup(func() {
		cancel()
		_ = tx.Rollback()
	})
	return r
}

// race runs the second session and waits until it is blocked behind the
// first, then commits or rolls back the merge and returns the second
// session's result.
func (r *mergeRace) race(t *testing.T, commit bool, second func(ctx context.Context) error) error {
	t.Helper()
	var worker sync.WaitGroup
	t.Cleanup(func() { _ = r.tx.Rollback(); worker.Wait() })
	worker.Go(func() { r.done <- second(r.ctx) })

	require.Eventually(t, func() bool {
		var waiting bool
		err := r.database.GetContext(r.ctx, &waiting, recountRaceWaitingQuery, r.blocker)
		return err == nil && waiting
	}, mergeRaceWait, mergeRacePoll, "second session never waited for the open merge")
	if commit {
		require.NoError(t, r.tx.Commit())
	} else {
		require.NoError(t, r.tx.Rollback())
	}

	select {
	case err := <-r.done:
		return err
	case <-time.After(mergeRaceWait):
		t.Fatal("second session did not finish after the merge transaction ended")
		return nil
	}
}

// TestAttachHostWaitsForDeviceMerge attaches an unassigned host to a device
// whose merge has not committed yet. The attach must wait for the merge and
// follow its outcome: a committed merge leaves nothing to attach to.
func TestAttachHostWaitsForDeviceMerge(t *testing.T) {
	t.Run("commit", func(t *testing.T) { checkAttachDuringMerge(t, true) })
	t.Run("rollback", func(t *testing.T) { checkAttachDuringMerge(t, false) })
}

func checkAttachDuringMerge(t *testing.T, commit bool) {
	t.Helper()
	source, target, hostID := uuid.New(), uuid.New(), uuid.New()
	r := startMergeRace(t, source, target, func(database *DB) {
		// The source holds no address, so the merge moves no host rows and
		// only the device locks order the two sessions.
		_, err := database.ExecContext(t.Context(),
			`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.61', 'up')`, hostID)
		require.NoError(t, err)
	})

	err := r.race(t, commit, func(ctx context.Context) error {
		return NewDeviceRepository(r.database).AttachHost(ctx, source, hostID)
	})

	var owner uuid.NullUUID
	require.NoError(t, r.database.GetContext(r.ctx, &owner, `SELECT device_id FROM hosts WHERE id = $1`, hostID))
	if !commit {
		require.NoError(t, err)
		assert.Equal(t, uuid.NullUUID{UUID: source, Valid: true}, owner)
		return
	}
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err), "want a conflict, got %v", err)
	assert.False(t, owner.Valid, "a host may not be linked to a merged device, got %v", owner.UUID)
}

// TestOppositeMergeWaitsForDeviceMerge records X into Y while another
// session records Y into X. The second merge must wait and, once the first
// commits, be rejected because its target was absorbed.
func TestOppositeMergeWaitsForDeviceMerge(t *testing.T) {
	t.Run("commit", func(t *testing.T) { checkOppositeMerge(t, true) })
	t.Run("rollback", func(t *testing.T) { checkOppositeMerge(t, false) })
}

func checkOppositeMerge(t *testing.T, commit bool) {
	t.Helper()
	x, y := uuid.New(), uuid.New()
	r := startMergeRace(t, x, y, nil)

	err := r.race(t, commit, func(ctx context.Context) error {
		tx, err := r.database.BeginTx(ctx)
		if err != nil {
			return err
		}
		defer rollbackTx(tx)
		if err := recordMergeRace(ctx, tx, y, x, "b"); err != nil {
			return err
		}
		return tx.Commit()
	})

	merges := map[uuid.UUID]uuid.UUID{}
	rows, qerr := r.database.QueryContext(r.ctx, `SELECT source_device_id, target_device_id FROM device_merges`)
	require.NoError(t, qerr)
	defer func() { require.NoError(t, rows.Close()) }()
	for rows.Next() {
		var source, target uuid.UUID
		require.NoError(t, rows.Scan(&source, &target))
		merges[source] = target
	}
	require.NoError(t, rows.Err())

	if !commit {
		require.NoError(t, err)
		assert.Equal(t, map[uuid.UUID]uuid.UUID{y: x}, merges)
		return
	}
	require.Error(t, err)
	assert.NotNil(t, pq.As(err, mergeRaceRejected), "want SQLSTATE %s, got %v", mergeRaceRejected, err)
	assert.True(t, errors.IsConflict(sanitizeDBError("merge devices", err)),
		"SQLSTATE %s must map to a conflict", mergeRaceRejected)
	assert.Equal(t, map[uuid.UUID]uuid.UUID{x: y}, merges, "only the first merge may be recorded")
}
