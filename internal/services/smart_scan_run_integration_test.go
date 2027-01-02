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
	scanning.SetPostScanHook(func(_ *db.DB, ids []uuid.UUID, _ *uuid.UUID) {
		for _, id := range ids {
			workDone <- id
		}
	})
	t.Cleanup(func() { scanning.SetPostScanHook(nil) })
	readFault := &slowRunHost{smartHostRepository: smart.hostRepo}
	smart.hostRepo = readFault

	starter := &db.Starter{Kind: db.StarterUser, ID: "one", Name: "Example User"}
	active, err := svc.Start(db.WithStarter(ctx, starter), host)
	require.NoError(t, err)
	assert.Equal(t, db.RunRunning, active.State)
	readFault.until.Store(time.Now().Add(3 * time.Second).UnixNano())
	_, err = svc.Start(ctx, host)
	var conflict *SmartRunConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, SmartRunActive, conflict.Reason)
	assert.Equal(t, active.ID, conflict.RunID)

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
		require.NoError(t, inv.db.GetContext(ctx, &linked,
			"SELECT smart_scan_id FROM scan_jobs WHERE id=$1 AND started_by->>'name'=$2", id, starter.Name))
		assert.Equal(t, active.ID, linked)
		if i == 0 {
			require.NoError(t, dispatch.repo.StopScan(ctx, id, "fixture failure"))
			continue
		}
		if stage == db.StageServices {
			running, err := svc.Latest(ctx, host)
			require.NoError(t, err)
			assert.Equal(t, "Asking 1 port what runs on it. This can take a few minutes.", running.Stages[1].Result)
			assert.Contains(t, running.Stages[1].Reason, "Asks 1 port found open in an earlier scan.")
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
		assert.Equal(c, runNew, final.Stages[1].Change)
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

	first, err := svc.Start(ctx, host)
	require.NoError(t, err)
	job := nextRunJob(t, ctx, dispatch)
	_, err = svc.Stop(ctx, host, uuid.New())
	var conflict *SmartRunConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, SmartRunReplaced, conflict.Reason)
	assert.Equal(t, first.ID, conflict.RunID)
	running, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunRunning, running.State)
	stopped, err := svc.Stop(ctx, host, first.ID)
	require.NoError(t, err)
	assert.Equal(t, db.RunStopped, stopped.State)
	assert.Equal(t, db.RunStopped, stopped.Stages[0].State)
	assert.Empty(t, stopped.Stages[0].Result)
	assert.Equal(t, runNotStarted, stopped.Stages[1].State)
	assert.Empty(t, stopped.Stages[1].Reason)
	scan, err := dispatch.repo.GetScan(ctx, job)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusFailed, scan.Status)
	again, err := svc.Stop(ctx, host, first.ID)
	require.NoError(t, err)
	assert.Equal(t, db.RunStopped, again.State)

	second, err := svc.Start(ctx, host)
	require.NoError(t, err)
	nextRunJob(t, ctx, dispatch)
	svc.Shutdown(ctx)
	shutdown, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.RunInterrupted, shutdown.State)
	_, err = svc.Stop(ctx, host, first.ID)
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, second.ID, conflict.RunID)
	assert.Equal(t, db.RunFailed, shutdown.Stages[0].State)
	assert.Equal(t, "The check did not finish.", shutdown.Stages[0].Result)
	assert.Equal(t, runNotStarted, shutdown.Stages[1].State)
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
	asked, err := svc.Get(ctx, host, restarted.ID)
	require.NoError(t, err)
	assert.Equal(t, restarted, asked)
	_, err = svc.Get(ctx, host, uuid.New())
	require.True(t, apierrors.IsNotFound(err))
	scan, err = dispatch.repo.GetScan(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusFailed, scan.Status)

	inv.exec("DELETE FROM hosts WHERE id=$1", host)
	_, err = svc.Latest(ctx, host)
	require.True(t, apierrors.IsNotFound(err))
}

func TestSmartRunOfAHostWithoutOne(t *testing.T) {
	inv := newStoredInventory(t)
	host := inv.host("192.0.2.93")
	smart := NewSmartScanService(inv.db, profiles.NewManager(inv.db), nil, discardLogger())
	svc := NewSmartRunService(inv.db, smart, nil)

	_, err := svc.Latest(t.Context(), host)
	require.ErrorIs(t, err, db.ErrNoSmartRun)
	_, err = svc.Stop(t.Context(), host, uuid.New())
	require.True(t, apierrors.IsNotFound(err), "there is no such run to stop")
	_, err = svc.Latest(t.Context(), uuid.New())
	require.True(t, apierrors.IsNotFound(err), "an unknown host is not a host without a run")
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
	assert.Equal(t, address, run.Address)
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
		assert.Equal(c, runNotStarted, final.Stages[1].State)
		assert.Equal(c, address, final.Address, "the report keeps the address it scanned")
	}, 5*time.Second, 50*time.Millisecond)
	rows, _, err := dispatch.repo.ListScanRows(ctx, &db.ScanRowFilters{Kind: db.ScanKindSmart}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, db.ScanJobStatusFailed, rows[0].Status)
	assert.Equal(t, "The host no longer holds the address from the start of the run.", *rows[0].ErrorMessage)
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
			require.NoError(t, svc.store.Save(ctx, run.ID, db.RunDone, run.Report, false))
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

func TestSmartRunKeepsStagesStoredBeforeTheStoppedState(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	const address = "192.0.2.94"
	host := inv.host(address)
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	run := db.SmartRun{ID: uuid.New(), HostID: host, Address: address, Report: []byte(`{
		"end_reason":"The run was stopped.",
		"stages":[{"id":"port_expansion","state":"failed","result":"The check did not finish."},
		{"id":"service_scan","state":"skipped","reason":"The check did not start before the run ended."}]}`)}
	require.NoError(t, svc.store.Start(ctx, &run))
	require.NoError(t, svc.store.Save(ctx, run.ID, db.RunStopped, run.Report, false))
	stored, err := svc.Latest(ctx, host)
	require.NoError(t, err)
	require.Len(t, stored.Stages, 2)
	assert.Equal(t, "The check did not finish.", stored.Stages[0].Result)
	assert.Equal(t, runSkipped, stored.Stages[1].State)
	assert.Equal(t, "The check did not start before the run ended.", stored.Stages[1].Reason)
}

// The job's error text does not decide: only the outcome the worker recorded does.
func TestSmartRunExplainsChecksCutOffByATimeout(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	const address = "192.0.2.95"
	host := inv.host(address)
	repo := db.NewScanRepository(inv.db)
	svc := NewSmartRunService(inv.db, NewSmartScanService(inv.db, nil, nil, discardLogger()), repo.StopScan)

	record := func(t *testing.T, d db.ScanDecision, message string, checks map[string]string) *SmartRunReport {
		t.Helper()
		run := db.SmartRun{ID: uuid.New(), HostID: host, Address: address, Report: []byte(`{"stages":[]}`)}
		require.NoError(t, svc.store.Start(ctx, &run))
		options := &db.ScanRunOptions{SmartRunID: &run.ID}
		if d.Variant != db.VariantFull && d.Stage == db.StageIdentify {
			options.SmartRunPlugin = d.Variant
		}
		job, err := repo.CreateScan(ctx, db.CreateScanInput{
			Name: "fixture", Targets: []string{address}, ScanType: scanTypeConnect,
			Smart: db.StageKey{Address: address, Stage: d.Stage, Variant: d.Variant}, RunOptions: options,
		})
		require.NoError(t, err)
		for check, outcome := range checks {
			require.NoError(t, db.NewSmartRunRepository(inv.db).RecordCheck(ctx, job.ID, check, outcome))
		}
		require.NoError(t, repo.StartScan(ctx, job.ID))
		require.NoError(t, repo.StopScan(ctx, job.ID, message))
		report := newSmartRunReport(runFacts{})
		step := report.stage(d)
		step.State, step.StartedAt = db.RunRunning, new(time.Now())
		stage := &ScanStage{Stage: d.Stage, variant: d.Variant, runOptions: options}
		require.NoError(t, svc.recordStep(ctx, &report, step, stage, job.ID,
			fmt.Errorf("scan finished in state %q", db.ScanJobStatusFailed), runFacts{}, runFacts{}))
		require.NoError(t, svc.store.Save(ctx, run.ID, db.RunDone, run.Report, false))
		return &report
	}
	timedOut := map[string]string{scanning.RunCheckTimedOut: "true"}
	const reason = "The time ran out before this check recorded a result."

	t.Run("operating system", func(t *testing.T) {
		d := db.ScanDecision{Stage: db.StageOS}
		step := record(t, d, "scanner ended", timedOut).stage(d)
		assert.Equal(t, db.RunFailed, step.State)
		assert.Equal(t, "Could not identify the operating system. The check ran out of time.", step.Result)
		require.Len(t, step.Checks, 2)
		for _, check := range step.Checks {
			assert.Equal(t, runNotAsked, check.Outcome)
			assert.Equal(t, reason, check.Reason)
		}
	})
	t.Run("host given up on", func(t *testing.T) {
		d := db.ScanDecision{Stage: db.StageOS}
		checks := map[string]string{scanning.RunCheckTimedOut: "true", "port_counts": `{"TimedOut":true}`,
			"os_fingerprint": "asked|No operating system match was reported."}
		step := record(t, d, "scanner ended", checks).stage(d)
		assert.Equal(t, "Could not identify the operating system. The check ran out of time.", step.Result)
		assert.Empty(t, step.Checks[0].Reason)
		assert.Equal(t, reason, step.Checks[1].Reason)
	})
	t.Run("ports", func(t *testing.T) {
		d := db.ScanDecision{Stage: db.StagePorts}
		step := record(t, d, "scanner ended", timedOut).stage(d)
		assert.Equal(t, "Could not check which ports are open. The check ran out of time.", step.Result)
	})
	t.Run("product", func(t *testing.T) {
		d := db.ScanDecision{Stage: db.StageIdentify, Variant: "hp.printer"}
		report := record(t, d, "scanner ended", timedOut)
		check := report.plugin("hp.printer")
		assert.Equal(t, "The check ran out of time. HP printer could not be checked.", check.Result)
		assert.Equal(t, db.RunRunning, report.stage(d).State)
	})
	t.Run("other failure that mentions a timeout", func(t *testing.T) {
		d := db.ScanDecision{Stage: db.StageOS}
		step := record(t, d, "storage timed out", nil).stage(d)
		assert.Equal(t, "Could not identify the operating system.", step.Result)
	})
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

func TestSmartRunKeepsTheLastConfirmedService(t *testing.T) {
	inv := newStoredInventory(t)
	now := time.Now()
	const ip = "192.0.2.79"
	host := inv.host(ip)
	scanned := func(port int, service, product string, age time.Duration) {
		inv.portState(host, port, db.PortStateOpen, now.Add(-age))
		inv.exec(`UPDATE port_scans SET service_name=$3, service_product=NULLIF($4,'')
			WHERE host_id=$1 AND port=$2 AND state='open' AND service_name IS NULL`, host, port, service, product)
	}
	scanned(8001, "http", "Example httpd", time.Minute)
	scanned(8002, "ndmps", "", time.Minute)
	scanned(8003, "http", "Example httpd", 400*24*time.Hour) // no age limit
	scanned(8003, "tcpwrapped", "", time.Hour)
	scanned(8003, "squid-http", "", time.Minute)
	scanned(8004, "ftp", "Example ftpd", time.Hour)
	scanned(8004, "ssh", "OpenSSH", time.Minute)
	scanned(8005, "ftp", "Example ftpd", time.Hour)
	inv.portState(host, 8005, db.PortStateClosed, now.Add(-30*time.Minute))
	scanned(8005, "ftp", "", time.Minute)
	scanned(storedPort, "http", "Example httpd", time.Minute) // nmap's name with and without TLS
	banner := inv.banner(host, now.Add(-time.Hour), "HTTP/1.1 200", "")
	banner.Service = new("https")
	inv.saved(db.NewBannerRepository(inv.db).UpsertPortBanner(t.Context(), ip, banner))

	svc := NewSmartRunService(inv.db, NewSmartScanService(inv.db, nil, refreshDispatcher{}, discardLogger()), nil)
	confirmed := func() map[portKey]string {
		t.Helper()
		_, _, _, facts, err := svc.readOnce(t.Context(), host, nil)
		require.NoError(t, err)
		return facts.confirmed
	}
	want := map[portKey]string{
		{8001, "tcp"}: "http", {8003, "tcp"}: "http", {8004, "tcp"}: "ssh", {storedPort, "tcp"}: "https"}
	assert.Equal(t, want, confirmed())

	// With another device claiming the address, no reply is known to be the host's.
	inv.exec(`INSERT INTO host_mac_conflicts(host_id, reported_mac) VALUES($1, '02:00:00:00:00:99')`, host)
	assert.Empty(t, confirmed())
	inv.exec(`UPDATE hosts SET is_vip=true WHERE id=$1`, host)
	assert.Equal(t, want, confirmed(), "a floating address changes its MAC by design")
	inv.exec(`UPDATE hosts SET is_vip=false WHERE id=$1`, host)
	inv.exec(`DELETE FROM host_mac_conflicts WHERE host_id=$1`, host)
	assert.Equal(t, want, confirmed())
	inv.exec(`UPDATE hosts SET mac_address='02:00:00:00:00:98' WHERE id=$1`, host)
	assert.Empty(t, confirmed(), "the replies came from another device")
}
