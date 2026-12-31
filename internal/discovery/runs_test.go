package discovery

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// The database decides which update won. In both orders the probe returns
// while Stop is still waiting for the outcome of its conditional update.
func TestDiscover_StopDuringCompletion(t *testing.T) {
	for _, stopWins := range []bool{true, false} {
		name := "completion wins"
		if stopWins {
			name = "stop wins"
		}
		t.Run(name, func(t *testing.T) {
			engine, mock := newEngine(t)
			engine.exclusions = staticExclusions()
			obs := newRecordingObserver()
			engine.SetJobObserver(obs)
			mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(1, 1))
			expectRunStart(mock)
			rows := int64(1)
			if stopWins {
				rows = 0
			}
			mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(0, rows))
			started, release := make(chan struct{}), make(chan struct{})
			nmapexec.SetForTest(t, func(
				ctx context.Context, _ string, _ ...nmap.Option,
			) (*nmapexec.Report, []string, error) {
				close(started)
				select {
				case <-release:
					return &nmapexec.Report{
						Run: nmap.Run{Stats: nmap.Stats{Hosts: nmap.HostStats{Down: 1, Total: 1}}},
					}, nil, nil
				case <-ctx.Done():
					return nil, nil, nmap.ErrScanInterrupt
				}
			})
			job, err := engine.Discover(t.Context(), &Config{Network: "192.0.2.0/30", Method: methodPing})
			require.NoError(t, err)
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("probe did not start")
			}
			require.True(t, engine.Runs().Running(job.ID))
			tooLate := errors.New("no running row")
			err = engine.Runs().Stop(job.ID, func() error {
				close(release)
				require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil },
					time.Second, time.Millisecond)
				if stopWins {
					return nil
				}
				return tooLate
			})
			call := obs.waitFinished(t)
			assert.False(t, engine.Runs().Running(job.ID))
			if stopWins {
				require.NoError(t, err)
				require.EqualError(t, call.err, "stopped by user")
				assert.Equal(t, db.DiscoveryJobStatusFailed, call.job.Status)
				require.NotNil(t, call.job.ErrorMessage)
				assert.Equal(t, "stopped by user", *call.job.ErrorMessage)
			} else {
				require.ErrorIs(t, err, tooLate)
				assert.NoError(t, call.err)
				assert.Equal(t, db.DiscoveryJobStatusCompleted, call.job.Status)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDiscoveryStop_StaleCleanupDoesNotUnregisterReplacement(t *testing.T) {
	var runs Runs
	id := uuid.New()
	first, done := runs.Register(id)
	var next context.Context
	require.NoError(t, runs.Stop(id, func() error {
		// The old row has ended, but Stop has not canceled its probe yet.
		var release func()
		next, release = runs.Register(id)
		t.Cleanup(release)
		return nil
	}))
	require.ErrorIs(t, first.Err(), context.Canceled)
	done()
	require.NoError(t, next.Err())
	require.NoError(t, runs.Stop(id, func() error { return nil }))
	require.ErrorIs(t, next.Err(), context.Canceled)
}

func TestDiscover_StopDrainsWrites(t *testing.T) {
	var runs Runs
	id := uuid.New()
	run := runs.start(t.Context(), id)
	defer run.finish()
	writing, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	go run.record(func() {
		close(writing)
		<-release
	})
	<-writing
	stopped := make(chan error, 1)
	go func() { stopped <- runs.Stop(id, func() error { return nil }) }()
	select {
	case <-run.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("in-flight write was not canceled")
	}
	select {
	case <-stopped:
		t.Fatal("stop acknowledged before the write returned")
	default:
	}
	unblock()
	require.NoError(t, <-stopped)
	run.record(func() { t.Fatal("write after stop") })
}

func TestDiscover_StopDuringBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine, mock := newEngine(t)
		id := uuid.New()
		run := engine.runs.start(t.Context(), id)
		defer run.finish()
		require.NoError(t, engine.runs.Stop(id, func() error { return nil }))

		found := []Result{{IPAddress: net.ParseIP("192.0.2.1")}, {IPAddress: net.ParseIP("192.0.2.2")}}
		_, saved, err := engine.saveDiscoveredHostsInNetwork(run.ctx, "192.0.2.0/30", found, time.Time{})
		assert.Zero(t, saved)
		assert.ErrorIs(t, err, context.Canceled, "abort the batch instead of collecting per-host errors")

		called := false
		stored := false
		engine.SetResultsStoredHook(func() { stored = true })
		SetSweepHook(func(string) { called = true })
		defer SetSweepHook(nil)
		engine.recordResults(run.ctx, mustParseCIDR("192.0.2.0/30"), methodPing, sweep{hosts: found}, id)
		synctest.Wait()
		assert.False(t, stored, "a stopped batch should not announce stored results")
		assert.False(t, called, "a stopped sweep should not trigger enrichment")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
