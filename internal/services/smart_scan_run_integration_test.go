//go:build integration

package services

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

func TestSmartRunOrdersJobsAndContinuesAfterFailure(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	host := inv.host("192.0.2.71")
	inv.port(host, db.PortStateOpen, time.Now())
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger()).WithAutoProgression(0, 0)
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)
	svc.store = &runFaultStore{smartRunStore: svc.store}
	workDone := make(chan uuid.UUID, 2)
	scanning.SetPostScanHook(func(_ *db.DB, ids []uuid.UUID) {
		for _, id := range ids {
			workDone <- id
		}
	})
	t.Cleanup(func() { scanning.SetPostScanHook(nil) })
	readFault := &slowRunHost{smartHostRepository: smart.hostRepo}
	smart.hostRepo = readFault

	active, err := svc.Start(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunRunning, active.State)
	readFault.until.Store(time.Now().Add(3 * time.Second).UnixNano())
	_, err = svc.Start(ctx, host)
	require.True(t, apierrors.IsConflict(err))

	// Even between stage selection and enqueue, automatic work cannot join the run.
	h, err := inv.hosts.GetHost(ctx, host)
	require.NoError(t, err)
	assert.False(t, smart.autoQueueStage(ctx, h, &ScanStage{Stage: db.StageOS}))

	for i, stage := range []string{db.StagePorts, db.StageServices, db.StageIdentity, db.StageIdentify, db.StageOS} {
		id := nextRunJob(t, ctx, dispatch)
		var stored string
		require.NoError(t, inv.db.GetContext(ctx, &stored, "SELECT smart_stage FROM scan_jobs WHERE id=$1", id))
		assert.Equal(t, stage, stored)
		var linked uuid.UUID
		err := inv.db.GetContext(ctx, &linked, "SELECT run_id FROM smart_scan_run_steps WHERE scan_id=$1", id)
		require.NoError(t, err)
		assert.Equal(t, active.ID, linked)
		if i == 0 {
			require.NoError(t, dispatch.repo.StopScan(ctx, id, "fixture failure"))
			continue
		}
		if stage == db.StageServices {
			checkRepo := db.NewSmartRunRepository(inv.db)
			require.NoError(t, checkRepo.RecordCheck(ctx, id, "greeting/tcp/22", "answered|OpenSSH 9.2"))
		}
		require.NoError(t, dispatch.repo.StartScan(ctx, id))
		require.NoError(t, dispatch.repo.CompleteScan(ctx, id))
	}

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		final, err := svc.Latest(ctx, host)
		require.NoError(c, err)
		require.Equal(c, db.RunDone, final.State)
		require.Len(c, final.Stages, 6)
		assert.Equal(c, db.RunFailed, final.Stages[0].State)
		assert.Equal(c, "OpenSSH 9.2 on port 22.", final.Stages[1].Result)
		assert.Equal(c, runSame, final.Stages[1].Change)
		require.Len(c, final.Stages[1].Checks, 1)
		assert.Equal(c, 22, final.Stages[1].Checks[0].Ports[0].Port)
		assert.Equal(c, runSkipped, final.Stages[4].State)
		assert.Equal(c, db.RunDone, final.Stages[5].State)
		assert.NotNil(c, final.FinishedAt)
	}, 5*time.Second, 50*time.Millisecond)
	select {
	case id := <-workDone:
		assert.Equal(t, host, id)
	case <-ctx.Done():
		t.Fatal("run did not call the post-scan hook")
	}
	assert.Empty(t, workDone)
}

func nextRunJob(t *testing.T, ctx context.Context, dispatch refreshDispatcher) uuid.UUID {
	t.Helper()
	select {
	case id := <-dispatch.queued:
		return id
	case <-ctx.Done():
		t.Fatal("Smart Scan did not queue the expected stage")
		return uuid.Nil
	}
}

func TestSmartRunStopRestartAndHostDeletion(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	host := inv.host("192.0.2.72")
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)

	_, err := svc.Start(ctx, host)
	require.NoError(t, err)
	job := nextRunJob(t, ctx, dispatch)
	stopped, err := svc.Stop(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunStopped, stopped.State)
	assert.Equal(t, db.RunFailed, stopped.Stages[0].State)
	assert.Equal(t, runSkipped, stopped.Stages[1].State)
	scan, err := dispatch.repo.GetScan(ctx, job)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusFailed, scan.Status)

	_, err = svc.Start(ctx, host)
	require.NoError(t, err)
	nextRunJob(t, ctx, dispatch)
	svc.Shutdown(ctx)
	shutdown, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunInterrupted, shutdown.State)
	require.NoError(t, svc.Bind(ctx))

	// Persist a run and pending job as if the server exited before marking either terminal.
	orphan := db.SmartRun{ID: uuid.New(), HostID: host, Address: "192.0.2.72", Report: []byte(`{"stages":[]}`)}
	require.NoError(t, svc.store.Start(ctx, &orphan))
	runID := orphan.ID
	pending, err := dispatch.repo.CreateScan(ctx, db.CreateScanInput{
		Name: "fixture", Targets: []string{orphan.Address}, ScanType: scanTypeConnect,
		Smart:      db.StageKey{Address: orphan.Address, Stage: db.StagePorts},
		RunOptions: &db.ScanRunOptions{SmartRunID: &runID},
	})
	require.NoError(t, err)
	require.NoError(t, svc.Bind(ctx))
	restarted, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunInterrupted, restarted.State)
	scan, err = dispatch.repo.GetScan(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusFailed, scan.Status)

	inv.exec("DELETE FROM hosts WHERE id=$1", host)
	_, err = svc.Latest(ctx, host)
	require.True(t, apierrors.IsNotFound(err))
}

func TestSmartRunWaitsForManualScanAndStopsAfterAddressChange(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const address = "192.0.2.91"
	host := inv.host(address)
	inv.exec(`UPDATE scan_profiles SET timing='polite',
		options=options || '{"max_rate_pps":10,"scan_delay":"250ms"}'::jsonb WHERE id='generic'`)
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, profiles.NewManager(inv.db), dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)
	manual, err := dispatch.repo.CreateScan(ctx, db.CreateScanInput{
		Name: "Manual inventory", Targets: []string{address}, ScanType: scanTypeConnect,
	})
	require.NoError(t, err)
	require.NoError(t, dispatch.repo.QueueScan(ctx, manual.ID))
	run, err := svc.Start(ctx, host)
	require.NoError(t, err)
	select {
	case <-dispatch.queued:
		t.Fatal("a run stage queued beside the manual scan")
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, dispatch.repo.StopScan(ctx, manual.ID))
	id := nextRunJob(t, ctx, dispatch)
	scan, err := dispatch.repo.GetScan(ctx, id)
	require.NoError(t, err)
	assert.Contains(t, scan.Ports, "5432")
	require.NotNil(t, scan.RunOptions)
	assert.Equal(t, "polite", scan.RunOptions.Timing)
	assert.Equal(t, 10, scan.RunOptions.MaxRatePPS)
	assert.Equal(t, "250ms", scan.RunOptions.ScanDelay)
	before, err := db.NewSmartRunRepository(inv.db).CanScan(ctx, run.ID)
	require.NoError(t, err)
	require.True(t, before)
	inv.exec("UPDATE hosts SET ip_address='192.0.2.93' WHERE id=$1", host)
	after, err := db.NewSmartRunRepository(inv.db).CanScan(ctx, run.ID)
	require.NoError(t, err)
	require.False(t, after)
	require.NoError(t, dispatch.repo.StopScan(ctx, id))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		final, err := svc.Latest(ctx, host)
		require.NoError(c, err)
		assert.NotEqual(c, db.RunRunning, final.State)
		assert.Equal(c, runSkipped, final.Stages[1].State)
	}, 5*time.Second, 50*time.Millisecond)
}

func TestSmartRunRetainsFiveAndRecoversOrphan(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	const address = "192.0.2.92"
	host := inv.host(address)
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)
	for i := range 7 {
		run := db.SmartRun{ID: uuid.New(), HostID: host, Address: address, Report: []byte(`{"stages":[]}`)}
		require.NoError(t, svc.store.Start(ctx, &run))
		if i < 6 {
			require.NoError(t, svc.store.Save(ctx, run.ID, db.RunDone, run.Report))
		}
	}
	stopped, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunInterrupted, stopped.State)
	assert.Equal(t, "The run ended before this check finished.", stopped.EndReason)
	var count int
	require.NoError(t, inv.db.GetContext(ctx, &count, "SELECT count(*) FROM smart_scan_runs WHERE host_id=$1", host))
	assert.Equal(t, 5, count)
}

type slowRunHost struct {
	smartHostRepository
	until atomic.Int64
}

func (r *slowRunHost) GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error) {
	if time.Now().UnixNano() < r.until.Load() {
		return nil, fmt.Errorf("temporary host read failure")
	}
	return r.smartHostRepository.GetHost(ctx, id)
}

func TestSmartRunAllowsAutomaticFullTCPAndTimingSample(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const address = "192.0.2.153"
	host := inv.host(address)
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	source := db.ScanSourceAuto
	for _, stage := range []string{db.StageFullTCP, db.StageSample} {
		job, err := dispatch.repo.CreateScan(ctx, db.CreateScanInput{
			Name: "fixture", Targets: []string{address}, ScanType: scanTypeConnect,
			Smart: db.StageKey{Address: address, Stage: stage}, Source: &source,
		})
		require.NoError(t, err)
		require.NoError(t, dispatch.repo.QueueScan(ctx, job.ID))
	}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)
	_, err := svc.Start(ctx, host)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, nextRunJob(t, ctx, dispatch))
}
