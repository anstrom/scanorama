//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestDeleteNetwork_CompletionLockOrder(t *testing.T) {
	for _, kind := range []string{"discovery update", "discovery save", "discovery stop", "recovery", "scan"} {
		t.Run(kind, func(t *testing.T) {
			f, ctx := newMergeRace(t)
			network, job := uuid.New(), uuid.New()
			f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lock test', $2)`, network, mergeSubnet)
			var complete func() error
			if kind != "scan" {
				f.exec(`INSERT INTO discovery_jobs (id, network_id, network, status, method, started_at)
					VALUES ($1, $2, $3, 'running', 'ping', now())`, job, network, mergeSubnet)
				complete = func() error { return finishDiscoveryForLockTest(t, ctx, f.db, kind, job, network) }
			} else {
				f.exec(`INSERT INTO scan_jobs (id, network_id, status, started_at, execution_details)
					VALUES ($1, $2, 'running', now(), jsonb_build_object('scan_targets', ARRAY[$3::text]))`,
					job, network, mergeSubnet)
				complete = func() error { return NewScanRepository(f.db).CompleteScan(ctx, job) }
			}
			checkDeleteLockOrder(t, f, ctx, `SELECT FROM networks WHERE id = $1 FOR UPDATE`,
				`DELETE FROM networks WHERE id = $1`, network, complete)
		})
	}
}

func finishDiscoveryForLockTest(
	t *testing.T, ctx context.Context, database *DB, kind string, job, network uuid.UUID,
) error {
	t.Helper()
	repo := NewDiscoveryRepository(database)
	status, now := DiscoveryJobStatusCompleted, time.Now()
	switch kind {
	case "discovery save":
		_, cidr, _ := net.ParseCIDR(mergeSubnet)
		return repo.SaveDiscoveryJob(ctx, &DiscoveryJob{
			ID: job, NetworkID: &network, Network: NetworkAddr{IPNet: *cidr}, Method: DiscoveryMethodPing,
			Status: status, CreatedAt: now, CompletedAt: &now,
		})
	case "discovery stop":
		return repo.StopDiscoveryJob(ctx, job, "test stop")
	case "recovery":
		_, err := RecoverStaleJobs(ctx, database)
		return err
	default:
		_, err := repo.UpdateDiscoveryJob(ctx, job, UpdateDiscoveryJobInput{Status: &status, CompletedAt: &now})
		return err
	}
}

func checkDeleteLockOrder(t *testing.T, f *mergeFixture, ctx context.Context, lock, deleteSQL string,
	id uuid.UUID, write func() error,
) {
	t.Helper()
	tx, pid := startLockTestTx(t, f, ctx)
	_, err := tx.ExecContext(ctx, lock, id)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- write() }()
	f.waiting(ctx, t, pid)

	_, deleteErr := tx.ExecContext(ctx, deleteSQL, id)
	if deleteErr == nil {
		deleteErr = tx.Commit()
	} else {
		rollbackTx(tx)
	}
	writeErr := <-done
	require.NoError(t, deleteErr)
	require.NoError(t, writeErr)
}

func startLockTestTx(t *testing.T, f *mergeFixture, ctx context.Context) (_ *sqlx.Tx, pid int) {
	t.Helper()
	tx, err := f.db.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })
	require.NoError(t, tx.GetContext(ctx, &pid, `SELECT pg_backend_pid()`))
	return tx, pid
}
