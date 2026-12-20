//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// An uncommitted merge at a different address claims the candidate MAC.
// Replace must wait for that decision before reading eligibility.
func TestHostAddressReplaceWaitsForMerge(t *testing.T) {
	f := newReplaceFixture(t)
	f.database.SetMaxOpenConns(3)
	id, _, _ := f.hold(t)
	replace := f.reviewReplace(t)
	other := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$1 WHERE id=$2", other, f.other)
	require.NoError(t, err)
	report := f.report(macConflictCandidate)
	report.HostID, report.ObservedIP = f.other, macConflictOtherIP
	claim, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, f.other, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].MergeAvailable)

	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	tx, err := f.database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, lockAddressReview(ctx, tx, f.other, claim, HostAddressDecision{Action: decisionMerge}))
	require.NoError(t, rows[0].saveDecision(ctx, tx, f.other, decisionMerge, actor, nil))

	checkReplacementWaits(t, f, ctx, tx, id, replace)
}

func TestHostAddressReplaceWaitsForDeviceLink(t *testing.T) {
	f := newReplaceFixture(t)
	f.database.SetMaxOpenConns(3)
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$1 WHERE id=$2",
		macConflictCandidate, f.other)
	require.NoError(t, err)
	id, _, _ := f.hold(t)
	replace := f.reviewReplace(t)
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	tx, err := f.database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(ctx, "UPDATE hosts SET device_id=$1 WHERE id=$2", f.device, f.other)
	require.NoError(t, err)
	checkReplacementWaits(t, f, ctx, tx, id, replace)
}

func checkReplacementWaits(
	t *testing.T, f *replaceFixture, ctx context.Context, tx *sqlx.Tx, id uuid.UUID, replace HostAddressDecision,
) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		_ = tx.Rollback()
		workers.Wait()
	}()
	var blocker int
	require.NoError(t, tx.GetContext(ctx, &blocker, "SELECT pg_backend_pid()"))
	actor := DecisionActor{Kind: "config_key"}
	result := make(chan error, 1)
	workers.Go(func() {
		result <- f.repo.DecideHostAddressCandidate(ctx, f.host, id, replace, actor)
	})
	require.Eventually(t, func() bool {
		var waiting bool
		err := f.database.GetContext(ctx, &waiting, recountRaceWaitingQuery, blocker)
		return err == nil && waiting
	}, 10*time.Second, 10*time.Millisecond, "replacement did not wait for a competing device claim")
	require.NoError(t, tx.Commit())
	err := <-result
	require.True(t, apierrors.IsConflict(err), "%v", err)
	f.assertUntouched(t)
	require.Zero(t, f.count(t, "SELECT count(*) FROM host_address_decisions WHERE host_id=$1", f.host))
	require.Equal(t, 1, f.count(t, "SELECT count(*) FROM hosts WHERE ip_address=$1", macConflictIP))
	require.False(t, f.pending(t, 0, 1, 1)[0].ReplaceAvailable)
}
