package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// fakeScanJobs keeps the submitted fields for duplicate checks. The names
// are only used to assert what is shown to users.
type fakeScanJobs struct {
	mu   sync.Mutex
	jobs []db.CreateScanInput
}

func withPriorStage(ip, stage string) *fakeScanJobs {
	return &fakeScanJobs{jobs: []db.CreateScanInput{{
		Smart: db.StageKey{Address: ip, Stage: stage}, Name: smartScanName(ip, stage),
	}}}
}

func (f *fakeScanJobs) createScan(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
	// Widen the window between the stage check and the insert so that a
	// missing lock shows up as a duplicate.
	time.Sleep(5 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, in)
	return &db.Scan{ID: uuid.New()}, nil
}

func (f *fakeScanJobs) taken(_ context.Context, key db.StageKey, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.jobs {
		if f.jobs[i].Smart == key {
			return true, nil
		}
	}
	return false, nil
}

func TestDuplicateCheckUsesPeriodAndIgnoresDisplayName(t *testing.T) {
	jobs := &fakeScanJobs{}
	key := db.StageKey{Address: "192.0.2.5", Stage: stageOSDetection, Period: 3}
	_, err := jobs.createScan(t.Context(), db.CreateScanInput{Smart: key, Name: "renamed"})
	require.NoError(t, err)
	active, err := jobs.taken(t.Context(), key, time.Time{})
	require.NoError(t, err)
	assert.True(t, active)
	key.Period++
	active, err = jobs.taken(t.Context(), key, time.Time{})
	require.NoError(t, err)
	assert.False(t, active)
}

func (f *fakeScanJobs) queued() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, len(f.jobs))
	for i := range f.jobs {
		names[i] = f.jobs[i].Name
	}
	return names
}

// stubEnqueuer accepts every scan without running it.
type stubEnqueuer struct {
	err error
}

func (e stubEnqueuer) Enqueue(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	if e.err != nil {
		return nil, e.err
	}
	return &db.Scan{ID: id}, nil
}

// staticHostRepo serves fixed hosts and is safe for concurrent use, unlike
// mockSmartHostRepo, which records calls.
type staticHostRepo struct {
	hosts map[uuid.UUID]*db.Host
}

func (r *staticHostRepo) BatchSkips(
	context.Context, db.HostFilters, int, *time.Time,
) ([]db.BatchSkip, error) {
	return nil, nil
}

func (r *staticHostRepo) GetHost(_ context.Context, id uuid.UUID) (*db.Host, error) {
	return r.hosts[id], nil
}

func (r *staticHostRepo) ListHosts(
	_ context.Context, _ *db.HostFilters, _, _ int,
) ([]*db.Host, int64, error) {
	return nil, 0, nil
}

func (r *staticHostRepo) RecalculateKnowledgeScore(_ context.Context, _ uuid.UUID) error { return nil }

func (r *staticHostRepo) RefreshDeviceType(_ context.Context, _ uuid.UUID) error { return nil }

func newDedupeSvc(t *testing.T, jobs *fakeScanJobs, hosts ...*db.Host) *SmartScanService {
	t.Helper()
	byID := make(map[uuid.UUID]*db.Host, len(hosts))
	for _, h := range hosts {
		h.KnowledgeScore = 10
		byID[h.ID] = h
	}
	return &SmartScanService{
		logger:                discardLogger(),
		hostRepo:              &staticHostRepo{hosts: byID},
		scanRepo:              &mockSmartScanRepo{createScanFn: jobs.createScan},
		autoProgressEnabled:   true,
		autoProgressThreshold: AutoProgressDefaultThreshold,
		autoProgressWindow:    24 * time.Hour,
		knowledgeFn:           testKnowledge(false, false),
		stageTakenFn:          jobs.taken,
		// A dispatcher keeps createAndQueueScan from starting a real scan.
		dispatcher: stubEnqueuer{},
	}
}

// TestReEvaluateHosts_ConcurrentHooksQueueStageOnce runs several post-scan
// evaluations of the same host at once, as overlapping scan completions do,
// and expects one scan to be queued.
func TestReEvaluateHosts_ConcurrentHooksQueueStageOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.1.221")
	svc := newDedupeSvc(t, jobs, host)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})
		}()
	}
	wg.Wait()

	assert.Equal(t, []string{"Smart Scan: 10.0.1.221 [os_detection]"}, jobs.queued())
}

// TestReEvaluateHosts_RepeatedHookQueuesStageOnce covers the sequential case:
// the evaluation that follows the auto scan's own completion must not queue
// the same stage again.
func TestReEvaluateHosts_RepeatedHookQueuesStageOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.1.222")
	svc := newDedupeSvc(t, jobs, host)

	for range 3 {
		svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})
	}

	assert.Len(t, jobs.queued(), 1)
}

// TestReEvaluateHosts_DedupeIsPerHostAndStage verifies that other hosts, and
// another stage of the same host, still get their scans.
func TestReEvaluateHosts_DedupeIsPerHostAndStage(t *testing.T) {
	jobs := withPriorStage("192.0.2.223", stageOSDetection)
	named := hostUp("192.0.2.223")
	named.OSFamily = strPtr("Linux")
	named.Hostname = nil // OS known, no name: identity_enrichment
	other1 := hostUp("192.0.2.224")
	other2 := hostUp("192.0.2.225")
	svc := newDedupeSvc(t, jobs, named, other1, other2)

	var wg sync.WaitGroup
	for _, h := range []*db.Host{named, other1, other2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID})
		}()
	}
	wg.Wait()

	assert.ElementsMatch(t, []string{
		"Smart Scan: 192.0.2.223 [os_detection]",
		"Smart Scan: 192.0.2.223 [identity_enrichment]",
		"Smart Scan: 192.0.2.224 [os_detection]",
		"Smart Scan: 192.0.2.225 [os_detection]",
	}, jobs.queued())
}

// TestReEvaluateHosts_StageCheckErrorSkipsQueue verifies that a failed stage
// check queues nothing rather than risking a duplicate.
func TestReEvaluateHosts_StageCheckErrorSkipsQueue(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("192.0.2.226")
	svc := newDedupeSvc(t, jobs, host)
	var gotKey db.StageKey
	var gotSince time.Time
	svc.stageTakenFn = func(_ context.Context, key db.StageKey, since time.Time) (bool, error) {
		gotKey, gotSince = key, since
		return false, errors.New("connection reset")
	}

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})

	assert.Empty(t, jobs.queued())
	assert.Equal(t, db.StageKey{Address: "192.0.2.226", Stage: stageOSDetection}, gotKey)
	require.False(t, gotSince.IsZero())
	assert.WithinDuration(t, time.Now().Add(-24*time.Hour), gotSince, time.Minute,
		"the check must look back over the auto-progression window")
}

// TestCreateAndQueueScan_FailsUnqueuedScan verifies that a smart scan whose
// row was created but which could not be queued (dispatcher) or started (no
// dispatcher) is marked failed instead of staying pending forever.
func TestCreateAndQueueScan_FailsUnqueuedScan(t *testing.T) {
	scanID := uuid.New()
	tests := map[string]func(svc *SmartScanService){
		"enqueue fails": func(svc *SmartScanService) {
			svc.dispatcher = stubEnqueuer{err: errors.New("queue unavailable")}
		},
		"start fails": func(svc *SmartScanService) {
			svc.dispatcher = nil
			svc.scanRepo = &mockSmartScanRepo{
				createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
					return &db.Scan{ID: scanID}, nil
				},
				startScanFn: func(_ context.Context, _ uuid.UUID) error { return errors.New("conflict") },
			}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			svc := &SmartScanService{
				logger: discardLogger(),
				scanRepo: &mockSmartScanRepo{
					createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
						return &db.Scan{ID: scanID}, nil
					},
				},
			}
			var failed []uuid.UUID
			svc.failUnqueuedFn = func(_ context.Context, id uuid.UUID) error {
				failed = append(failed, id)
				return nil
			}
			setup(svc)

			_, err := svc.createAndQueueScan(context.Background(), hostUp("10.0.1.227"),
				&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)

			require.Error(t, err)
			assert.Equal(t, []uuid.UUID{scanID}, failed)
		})
	}
}

// TestCreateAndQueueScan_QueuedScanNotFailed verifies that a successful
// enqueue leaves the scan alone.
func TestCreateAndQueueScan_QueuedScanNotFailed(t *testing.T) {
	svc := &SmartScanService{
		logger: discardLogger(),
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
				return &db.Scan{ID: uuid.New()}, nil
			},
		},
		dispatcher: stubEnqueuer{},
		failUnqueuedFn: func(_ context.Context, _ uuid.UUID) error {
			t.Fatal("a queued scan must not be marked failed")
			return nil
		},
	}
	_, err := svc.createAndQueueScan(context.Background(), hostUp("10.0.1.228"),
		&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)
	require.NoError(t, err)
}

// TestCreateAndQueueScan_FailsUnqueuedScanWithCancelledContext verifies that
// the scan is still marked failed when the caller's context is already done
// (the enqueue may have failed because of it): failUnqueued uses its own.
func TestCreateAndQueueScan_FailsUnqueuedScanWithCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var gotErr error
	called := false
	svc := &SmartScanService{
		logger: discardLogger(),
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
				return &db.Scan{ID: uuid.New()}, nil
			},
		},
		dispatcher: stubEnqueuer{err: context.Canceled},
		failUnqueuedFn: func(fctx context.Context, _ uuid.UUID) error {
			called = true
			gotErr = fctx.Err()
			return nil
		},
	}

	_, err := svc.createAndQueueScan(ctx, hostUp("10.0.1.229"),
		&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)

	require.Error(t, err)
	require.True(t, called)
	assert.NoError(t, gotErr, "failUnqueued must not inherit the cancelled caller context")
}

// TestReEvaluateHosts_AfterIdentityScan evaluates a host the way the
// post-scan hook does once an identity scan and its enrichment are done
// (#1292). With a name stored the host moves on to the next stage; without
// one, the identity stage that just ran, whatever its source, is not queued
// again.
func TestReEvaluateHosts_AfterIdentityScan(t *testing.T) {
	tests := []struct {
		name     string
		hostname *string
		want     string // stage queued after the identity scan, "" for none
	}{
		{name: "name found", hostname: strPtr("nas.example.com"), want: stagePortExpansion},
		{name: "no name found", hostname: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jobs := withPriorStage("192.0.2.230", stageIdentityEnrichment)
			host := hostUp("192.0.2.230")
			host.Hostname = tt.hostname
			host.OSFamily = strPtr("linux")
			svc := newDedupeSvc(t, jobs, host)

			identity := smartScanName("192.0.2.230", stageIdentityEnrichment)

			svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})

			want := []string{identity}
			if tt.want != "" {
				want = append(want, smartScanName("192.0.2.230", tt.want))
			}
			assert.Equal(t, want, jobs.queued())
		})
	}
}

// inFlight answers the batch in-flight check from the recorded scans, which
// stand for scans still pending or running.
func (f *fakeScanJobs) inFlight(ctx context.Context, key db.StageKey) (bool, error) {
	return f.taken(ctx, key, time.Time{})
}

// newBatchDedupeSvc returns a service whose batches list hosts and record the
// scans they queue in jobs. Each host needs os_detection.
func newBatchDedupeSvc(t *testing.T, jobs *fakeScanJobs, hosts ...*db.Host) *SmartScanService {
	t.Helper()
	svc := newDedupeSvc(t, jobs, hosts...)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return hosts, int64(len(hosts)), nil
		},
	}
	svc.inFlightFn = jobs.inFlight
	return svc
}

// TestQueueBatch_BackToBackBatchesQueueOnce runs two batches in a row over
// the same hosts, as two trigger-batch calls did on the test VM (#1292): the
// second must queue nothing and count every host as skipped.
func TestQueueBatch_BackToBackBatchesQueueOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	hosts := []*db.Host{hostUp("10.0.2.1"), hostUp("10.0.2.2"), hostUp("10.0.2.3")}
	svc := newBatchDedupeSvc(t, jobs, hosts...)

	first, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 3, first.Queued)
	assert.Equal(t, 0, first.Skipped)

	second, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 0, first.InFlight)
	assert.Equal(t, 0, second.Queued)
	assert.Equal(t, 3, second.Skipped)
	assert.Equal(t, 3, second.InFlight)
	require.Len(t, second.Details, 3)
	for _, d := range second.Details {
		assert.Equal(t, reasonStageInFlight, d.Reason)
		assert.Empty(t, d.ScanID)
	}
	assert.Len(t, jobs.queued(), 3, "each host and stage is queued once")
}

// TestQueueBatch_SkipsStageInFlightFromAnySource checks that a batch skips a
// host whose stage an auto-progression scan already has in flight, and that
// the skipped host does not use up the batch limit.
func TestQueueBatch_SkipsStageInFlightFromAnySource(t *testing.T) {
	busy := hostUp("192.0.2.10")
	idle := hostUp("10.0.2.11")
	jobs := withPriorStage("192.0.2.10", stageOSDetection)
	svc := newBatchDedupeSvc(t, jobs, busy, idle)

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 1})
	require.NoError(t, err)

	assert.Equal(t, 1, result.Queued)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, 1, result.InFlight)
	require.Len(t, result.Details, 2)
	assert.Equal(t, busy.ID.String(), result.Details[0].HostID)
	assert.Equal(t, reasonStageInFlight, result.Details[0].Reason)
	assert.Equal(t, idle.ID.String(), result.Details[1].HostID)
	assert.NotEmpty(t, result.Details[1].ScanID)
}

// TestQueueBatch_OtherStageInFlightStillQueued checks that the dedupe is per
// host and stage: a scan of another stage in flight does not block the host.
func TestQueueBatch_OtherStageInFlightStillQueued(t *testing.T) {
	host := hostUp("192.0.2.20")
	jobs := withPriorStage("192.0.2.20", stageRefresh)
	svc := newBatchDedupeSvc(t, jobs, host)

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)

	assert.Equal(t, 1, result.Queued)
	assert.Equal(t, 0, result.Skipped)
}

// TestQueueBatch_InFlightCheckErrorSkipsHost checks that a failed in-flight
// check skips the host rather than risk a duplicate.
func TestQueueBatch_InFlightCheckErrorSkipsHost(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.2.30")
	svc := newBatchDedupeSvc(t, jobs, host)
	svc.inFlightFn = func(_ context.Context, _ db.StageKey) (bool, error) {
		return false, errors.New("connection reset")
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)

	assert.Equal(t, 0, result.Queued)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, 0, result.InFlight, "an unknown state is not counted as in flight")
	require.Len(t, result.Details, 1)
	assert.Contains(t, result.Details[0].Reason, "connection reset")
	assert.Empty(t, jobs.queued())
}

// TestQueueBatch_ConcurrentBatchesQueueOnce runs batches over the same hosts
// at once, and alongside a post-scan hook, and expects each host's stage to
// be queued once.
func TestQueueBatch_ConcurrentBatchesQueueOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	hosts := []*db.Host{hostUp("10.0.2.40"), hostUp("10.0.2.41")}
	svc := newBatchDedupeSvc(t, jobs, hosts...)

	var wg sync.WaitGroup
	var mu sync.Mutex
	queued, skipped := 0, 0
	for range 4 {
		wg.Go(func() {
			result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
			assert.NoError(t, err)
			mu.Lock()
			queued += result.Queued
			skipped += result.Skipped
			mu.Unlock()
		})
	}
	wg.Go(func() { svc.ReEvaluateHosts(nil, []uuid.UUID{hosts[0].ID, hosts[1].ID}) })
	wg.Wait()

	assert.Len(t, jobs.queued(), 2, "each host and stage is queued once")
	assert.LessOrEqual(t, queued, 2)
	assert.Equal(t, 4*len(hosts), queued+skipped, "every batch accounts for every host")
}
