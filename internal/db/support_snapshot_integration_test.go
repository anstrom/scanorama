//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestSupportWaitsBeforeSnapshot(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.61"
	id := f.host(ip)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	writer, err := f.db.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(writer)
	// Like a decision, this changes related rows without updating hosts.
	_, err = lockDecisionHost(ctx, writer, id)
	require.NoError(t, err)
	repo := NewIdentityRepository(f.db)
	type outcome struct {
		report *IdentityReport
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		report, err := repo.Host(ctx, id, nil)
		done <- outcome{report, err}
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := writer.GetContext(ctx, &waiting, `SELECT EXISTS (SELECT FROM pg_locks
			WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`)
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond)
	err = importObservation(ctx, writer.Tx, id, ip, time.Now(), identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Add(-time.Minute),
	})
	require.NoError(t, err)
	require.NoError(t, writer.Commit())
	got := <-done
	require.NoError(t, got.err)
	require.Len(t, got.report.History, 1)
	again, err := repo.Host(ctx, id, &identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now(),
	})
	require.NoError(t, err)
	require.Len(t, again.History, 2)
	assert.Equal(t, got.report.History[0].ID, again.History[0].ID)
	assert.NotEmpty(t, again.History[1].ID)
}

func TestSupportConcurrentReaders(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.62")
	choice := hardwareChoice("")
	choice.Target.ProductID = "apple-iphone-6"
	f.choose(id, choice)
	repo := NewIdentityRepository(f.db)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	f.db.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const readers = 12
	type outcome struct {
		report *IdentityReport
		err    error
	}
	for range 2 {
		start, done := make(chan struct{}), make(chan outcome, readers)
		for range readers {
			go func() {
				<-start
				report, err := repo.Host(ctx, id, nil)
				done <- outcome{report, err}
			}()
		}
		close(start)
		for range readers {
			got := <-done
			require.NoError(t, got.err)
			require.Len(t, got.report.Findings, 1)
			assert.Len(t, got.report.Findings[0].Events, 1)
		}
	}
	var before, after string
	const revision = "SELECT xmin::text FROM identity_findings WHERE host_id=$1"
	require.NoError(t, f.db.GetContext(ctx, &before, revision, id))
	_, err := repo.Host(ctx, id, nil)
	require.NoError(t, err)
	require.NoError(t, f.db.GetContext(ctx, &after, revision, id))
	assert.Equal(t, before, after, "a check without changes must not rewrite findings")
}

func TestSupportDropsStaleSave(t *testing.T) {
	for _, change := range []string{"new evaluation", "new period", "rejection"} {
		t.Run(change, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			id := f.host("192.0.2.63")
			choice := hardwareChoice("")
			choice.Target.ProductID = "apple-iphone-6"
			selected := f.choose(id, choice)
			repo := NewIdentityRepository(f.db)
			repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
			read, err := repo.BeginInventory(f.ctx)
			require.NoError(t, err)
			old, version, err := read.supportReport(read.Context(f.ctx), id, true)
			read.Close()
			require.NoError(t, err)
			require.NotNil(t, version)
			require.Len(t, old.Findings, 1)

			switch change {
			case "new evaluation":
				_, err = repo.Host(f.ctx, id, nil)
				require.NoError(t, err)
			case "new period":
				f.reclaim(id)
			case "rejection":
				choice.Action, choice.Supersedes = identity.ActionReject, []string{selected.ID}
				f.choose(id, choice)
			}
			const revision = "SELECT COALESCE((SELECT xmin::text FROM identity_findings WHERE host_id=$1), '')"
			var before, after string
			require.NoError(t, f.db.GetContext(f.ctx, &before, revision, id))
			assert.Equal(t, change == "new evaluation", before != "")
			require.NoError(t, repo.saveCurrentFindings(f.ctx, id, *version, old))
			require.NoError(t, f.db.GetContext(f.ctx, &after, revision, id))
			assert.Equal(t, before, after)
		})
	}
}
